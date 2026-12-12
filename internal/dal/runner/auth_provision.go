package runner

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
)

const (
	authReady  = "dalgona-auth-ready\n"
	authStored = "dalgona-auth-stored\n"
)

func SendBoxAuth(stream io.ReadWriter, source *os.File) error {
	info, err := source.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("auth.json is not a regular file")
	}
	if !authResponse(stream, authReady) {
		return errors.New("box refused credential provisioning")
	}
	if _, err := fmt.Fprintf(stream, "%d\n", info.Size()); err != nil {
		return err
	}
	encoder := base64.NewEncoder(base64.StdEncoding, stream)
	if _, err := io.CopyN(encoder, source, info.Size()); err != nil {
		return err
	}
	if err := encoder.Close(); err != nil {
		return err
	}
	if !authResponse(stream, authStored) {
		return errors.New("box did not confirm credential installation")
	}
	return nil
}

func authResponse(r io.Reader, want string) bool {
	reply := make([]byte, len(want))
	_, err := io.ReadFull(r, reply)
	return err == nil && string(reply) == want
}

func ProvisionAuthMain(args []string, stdin io.Reader, stdout io.Writer) int {
	if len(args) != 0 || serverSandboxFloor() != SandboxOff {
		return 2
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return 1
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return 1
	}
	defer func() { _ = root.Close() }()
	if err := provisionBoxAuth(root, stdin, stdout); err != nil {
		return 1
	}
	return 0
}

func provisionBoxAuth(home *os.Root, stdin io.Reader, stdout io.Writer) error {
	if err := home.Mkdir(".dalgona", 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	dir, err := home.OpenRoot(".dalgona")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if err := verifyBoxAuthDir(home, dir); err != nil {
		return err
	}
	if err := writeFull(stdout, []byte(authReady)); err != nil {
		return err
	}
	if err := receiveBoxAuth(dir, bufio.NewReader(stdin)); err != nil {
		return err
	}
	if err := syncFS(); err != nil {
		return err
	}
	return writeFull(stdout, []byte(authStored))
}

func verifyBoxAuthDir(home, dir *os.Root) error {
	pinned, err := dir.Lstat(".")
	if err != nil {
		return err
	}
	live, err := home.Lstat(".dalgona")
	if err != nil || !os.SameFile(pinned, live) {
		return errors.New("box credential directory changed or is a symlink")
	}
	return nil
}

func receiveBoxAuth(dir *os.Root, in *bufio.Reader) error {
	header, err := readLimitedLine(in, 20)
	if err != nil {
		return err
	}
	size, err := strconv.ParseInt(string(header), 10, 64)
	if err != nil || size < 0 {
		return errors.New("invalid credential size")
	}
	name := ".credentials-" + rand.Text() + ".tmp"
	file, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Remove(name) }()
	if err := file.Chmod(0o600); err != nil {
		return errors.Join(err, file.Close())
	}
	if _, err := io.CopyN(file, base64.NewDecoder(base64.StdEncoding, in), size); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := dir.Rename(name, "auth.json"); err != nil {
		return err
	}
	return syncRootDir(dir, ".")
}
