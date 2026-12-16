package diagram

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync/atomic"
	"time"

	"github.com/d2lang/d2/d2target"
)

type Options struct {
	Executable   string
	Args         []string
	Timeout      time.Duration
	MaxWorkers   int
	CacheEntries int
	RunFunc      func(ctx context.Context, req Request, kittyID uint32) (Result, error)
}

type Renderer struct {
	executable string
	args       []string
	timeout    time.Duration
	slots      chan struct{}
	cache      *Cache
	nextID     atomic.Uint32
	runFunc    func(ctx context.Context, req Request, kittyID uint32) (Result, error)
	onSpawn    func(pid int)
}

func NewRenderer(opts Options) *Renderer {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	workers := opts.MaxWorkers
	if workers <= 0 {
		workers = DefaultWorkers
	}
	args := opts.Args
	if len(args) == 0 {
		args = []string{WorkerArgument}
	}
	r := &Renderer{
		executable: opts.Executable,
		args:       args,
		timeout:    timeout,
		slots:      make(chan struct{}, workers),
		cache:      NewCache(opts.CacheEntries),
		runFunc:    opts.RunFunc,
	}
	r.nextID.Store(MinKittyImageID - 1)
	return r
}

func (r *Renderer) CacheLen() int {
	return r.cache.Len()
}

func (r *Renderer) Render(ctx context.Context, req Request) (Result, error) {
	kind, ok := ParseKind(string(req.Kind))
	if !ok {
		return Result{}, ErrUnsupported
	}
	if len(req.Source) > SourceLimit {
		return Result{}, ErrTooLarge
	}
	req.Kind = kind
	req = req.normalized()
	key := CacheKey(req)
	if cached, hit := r.cache.Get(key); hit {
		return cached, nil
	}
	return r.renderUncached(ctx, req, key)
}

func (r *Renderer) renderUncached(ctx context.Context, req Request, key [32]byte) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	select {
	case r.slots <- struct{}{}:
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	defer func() { <-r.slots }()
	if err := deadlineExpired(ctx); err != nil {
		return Result{}, err
	}
	var kittyID uint32
	if req.WantImage && req.Proto == ProtoKitty {
		kittyID = r.allocKittyID()
	}
	res, err := r.execute(ctx, req, kittyID)
	if err != nil {
		return Result{}, err
	}
	r.cache.Put(key, res)
	return res, nil
}

func deadlineExpired(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

func (r *Renderer) allocKittyID() uint32 {
	for {
		cur := r.nextID.Load()
		next := cur + 1
		if next < MinKittyImageID || next > maxKittyImageID {
			next = MinKittyImageID
		}
		if r.nextID.CompareAndSwap(cur, next) {
			return next
		}
	}
}

func (r *Renderer) execute(ctx context.Context, req Request, kittyID uint32) (Result, error) {
	if r.runFunc != nil {
		return r.runFunc(ctx, req, kittyID)
	}
	return r.runSubprocess(ctx, req, kittyID)
}

func (r *Renderer) resolveExecutable() (string, error) {
	if r.executable != "" {
		return r.executable, nil
	}
	return os.Executable()
}

func (r *Renderer) runSubprocess(ctx context.Context, req Request, kittyID uint32) (Result, error) {
	exe, err := r.resolveExecutable()
	if err != nil {
		return Result{}, err
	}
	payload, err := encodeWireRequest(wireRequest{
		Kind: string(req.Kind), Source: req.Source, MaxCols: req.MaxCols, MaxRows: req.MaxRows,
		Dark: req.Dark, Palette: req.Palette, Proto: string(req.Proto), WantImage: req.WantImage, KittyID: kittyID,
	})
	if err != nil {
		return Result{}, err
	}
	var stdin bytes.Buffer
	if err = writeFrame(&stdin, payload); err != nil {
		return Result{}, err
	}
	cmd := exec.CommandContext(ctx, exe, r.args...)
	configureWorkerCmd(cmd)
	cmd.Stdin = &stdin
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, err
	}
	if err := cmd.Start(); err != nil {
		return Result{}, err
	}
	if r.onSpawn != nil {
		r.onSpawn(cmd.Process.Pid)
	}
	return awaitWorker(ctx, cmd, stdout)
}

func awaitWorker(ctx context.Context, cmd *exec.Cmd, stdout io.ReadCloser) (Result, error) {
	stop := context.AfterFunc(ctx, func() { _ = stdout.Close() })
	frame, readErr := readFrame(stdout)
	stop()
	waitErr := cmd.Wait()
	if err := deadlineExpired(ctx); err != nil {
		return Result{}, err
	}
	if waitErr != nil {
		return Result{}, waitErr
	}
	if readErr != nil {
		return Result{}, readErr
	}
	return decodeWireResult(frame)
}

func WorkerMain(_ []string, stdin io.Reader, stdout, _ io.Writer) int {
	frame, err := readFrame(stdin)
	if err != nil {
		return 1
	}
	wreq, err := decodeWireRequest(frame)
	if err != nil {
		return 1
	}
	res := renderSafely(wreq)
	payload, err := encodeWireResult(res)
	if err != nil {
		return 1
	}
	if err := writeFrame(stdout, payload); err != nil {
		return 1
	}
	return 0
}

func renderSafely(wreq wireRequest) (res Result) {
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprintf("render panic: %v", r)
			res = Result{BoxErr: msg, ImageErr: msg}
		}
	}()
	req := Request{
		Kind:      Kind(wreq.Kind),
		Source:    wreq.Source,
		MaxCols:   wreq.MaxCols,
		MaxRows:   wreq.MaxRows,
		Dark:      wreq.Dark,
		Palette:   wreq.Palette,
		Proto:     ImageProto(wreq.Proto),
		WantImage: wreq.WantImage,
	}.normalized()
	return renderLocal(context.Background(), req, wreq.KittyID)
}

func renderLocal(ctx context.Context, req Request, kittyID uint32) Result {
	var res Result
	var compiled *d2target.Diagram
	if req.Kind == KindD2 {
		var err error
		if compiled, err = compileD2(ctx, req.Source); err != nil {
			res.BoxErr = err.Error()
			res.ImageErr = err.Error()
			return res
		}
	}
	fillBoxArt(ctx, req, compiled, &res)
	if req.WantImage {
		fillImage(ctx, req, compiled, kittyID, &res)
	}
	return res
}

func fillBoxArt(ctx context.Context, req Request, compiled *d2target.Diagram, res *Result) {
	var art string
	var err error
	switch req.Kind {
	case KindMermaid:
		art, err = renderMermaidBoxArt(req.Source, req.MaxCols)
	case KindD2:
		art, err = renderD2BoxArt(ctx, compiled, req.MaxCols)
	case KindSVG:
		err = errors.New("no text renderer for svg")
	default:
		err = ErrUnsupported
	}
	if err != nil {
		res.BoxErr = err.Error()
		return
	}
	res.BoxArt = art
}

func fillImage(ctx context.Context, req Request, compiled *d2target.Diagram, kittyID uint32, res *Result) {
	svg, profile, err := renderDiagramSVG(ctx, req, compiled)
	if err != nil {
		res.ImageErr = err.Error()
		return
	}
	img, err := rasterizeSVG(svg, profile, req.MaxCols, req.MaxRows)
	if err != nil {
		res.ImageErr = err.Error()
		return
	}
	res.ImageCols = img.cols
	res.ImageRows = img.rows
	encodeDiagramImage(req, img, kittyID, res)
}

func encodeDiagramImage(req Request, img rasterized, kittyID uint32, res *Result) {
	switch req.Proto {
	case ProtoNone:
	case ProtoKitty:
		upload, lines, err := EncodeKitty(img.png, kittyID, img.cols, img.rows)
		if err != nil {
			res.ImageErr = err.Error()
			return
		}
		res.KittyUpload = upload
		res.ImageLines = lines
		res.KittyID = kittyID
	case ProtoIterm:
		lines, err := EncodeIterm(string(req.Kind)+".png", img.png, img.cols, img.rows)
		if err != nil {
			res.ImageErr = err.Error()
			return
		}
		res.ImageLines = lines
	}
}
