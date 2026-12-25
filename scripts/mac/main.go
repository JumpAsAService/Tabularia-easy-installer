// mac makes the file for a Mac, from the two programs built for its two processors:
//
//	go run ./scripts/mac FILE.zip ARM64 AMD64
//
// They become one program, because nobody has to know which processor they have: it is what
// Apple's lipo does, and that is only on a Mac. And it goes in a zip, because a file that a
// browser downloads by itself has no permission to run.
package main

import (
	"archive/zip"
	"bytes"
	"debug/macho"
	"encoding/binary"
	"log"
	"os"
	"time"
)

// name ends as the files a double click opens in the Terminal.
const name = "tabularia-installer.command"

func main() {
	if len(os.Args) != 4 {
		log.Fatal("say FILE.zip and the two programs")
	}
	var parts [][]byte
	for _, file := range os.Args[2:] {
		b, err := os.ReadFile(file)
		if err != nil {
			log.Fatal(err)
		}
		parts = append(parts, b)
	}
	program, err := universal(parts...)
	if err != nil {
		log.Fatal(err)
	}
	b, err := zipped(program)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(os.Args[1], b, 0o644); err != nil {
		log.Fatal(err)
	}
}

// align is where each program may begin, as a power of two: on a page of memory, which on
// arm64 is of 16 KB.
const align = 14

// universal puts programs for different processors one after the other, under a table that
// says where each is. They are not changed, so the signature inside each stays good.
func universal(parts ...[]byte) ([]byte, error) {
	const page = 1 << align
	table := []uint32{macho.MagicFat, uint32(len(parts))}
	at := page
	for _, p := range parts {
		f, err := macho.NewFile(bytes.NewReader(p))
		if err != nil {
			return nil, err
		}
		table = append(table, uint32(f.Cpu), f.SubCpu, uint32(at), uint32(len(p)), align)
		at += (len(p) + page - 1) / page * page
	}
	out := make([]byte, 0, at)
	for _, n := range table {
		out = binary.BigEndian.AppendUint32(out, n)
	}
	for _, p := range parts {
		out = append(out, make([]byte, -len(out)&(page-1))...)
		out = append(out, p...)
	}
	return out, nil
}

// zipped is the program alone in a zip, with the permission to run.
func zipped(program []byte) ([]byte, error) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()}
	h.SetMode(0o755)
	w, err := z.CreateHeader(h)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(program); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
