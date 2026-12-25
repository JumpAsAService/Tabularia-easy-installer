package main

import (
	"archive/zip"
	"bytes"
	"debug/macho"
	"encoding/binary"
	"io"
	"testing"
)

// program is the least a Mac calls one: its header, and something after it.
func program(cpu macho.Cpu, rest string) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, macho.FileHeader{Magic: macho.Magic64, Cpu: cpu, Type: macho.TypeExec})
	b.Write(make([]byte, 4)) // reserved
	b.WriteString(rest)
	return b.Bytes()
}

// A Mac has to find its own program in the file, whole and at the beginning of a page, and to
// be allowed to run it.
func TestTheFileForAMac(t *testing.T) {
	arm, intel := program(macho.CpuArm64, "one, signed"), program(macho.CpuAmd64, "another")
	both, err := universal(arm, intel)
	if err != nil {
		t.Fatal(err)
	}
	b, err := zipped(both)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil || len(z.File) != 1 {
		t.Fatalf("%v, %d files", err, len(z.File))
	}
	if m := z.File[0].Mode(); m != 0o755 {
		t.Errorf("it may not be run: %v", m)
	}
	r, err := z.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	f, err := macho.NewFatFile(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]byte{arm, intel} {
		a := f.Arches[i]
		if a.Offset%(16<<10) != 0 {
			t.Errorf("%v begins at %d, in the middle of a page", a.Cpu, a.Offset)
		}
		if !bytes.Equal(got[a.Offset:a.Offset+a.Size], want) {
			t.Errorf("%v is not as it was", a.Cpu)
		}
	}
	if _, err := universal([]byte("not a program")); err == nil {
		t.Error("anything goes in")
	}
}
