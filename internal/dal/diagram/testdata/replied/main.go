package main

import (
	"encoding/binary"
	"io"
	"os"
	"time"
)

func main() {
	var size uint32
	if err := binary.Read(os.Stdin, binary.BigEndian, &size); err != nil || size == 0 {
		os.Exit(1)
	}
	if _, err := io.CopyN(io.Discard, os.Stdin, int64(size)); err != nil {
		os.Exit(1)
	}
	const reply = `{"boxArt":"done"}`
	frame := binary.BigEndian.AppendUint32(nil, uint32(len(reply)))
	if _, err := os.Stdout.Write(append(frame, reply...)); err != nil {
		os.Exit(1)
	}
	if err := os.WriteFile(os.Args[1], []byte("sent"), 0o600); err != nil {
		os.Exit(1)
	}
	time.Sleep(4 * time.Second)
}
