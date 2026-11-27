package main

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"io"
	"testing"
)

func TestNativeCompressionRoundTrip(t *testing.T) {
	for _, n := range []int{1, 255, 256, 4096} {
		data := bytes.Repeat([]byte{42}, n)
		var wire, work bytes.Buffer
		zw := zlib.NewWriter(io.Discard)
		if err := writeCompressedNative(&wire, data, 256, zw, &work); err != nil {
			t.Fatal(err)
		}
		got, err := readCompressedNative(bufio.NewReader(&wire), 256, 8192)
		if err != nil || !bytes.Equal(data, got) {
			t.Fatalf("round trip of %d bytes: %v", n, err)
		}
	}
}

func TestNativeCompressionRejectsOversizedOrMismatchedData(t *testing.T) {
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	if _, err := zw.Write(make([]byte, 512)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	for _, n := range []uint32{255, 256, 513, 4097} {
		body := append(statusAppendInt(nil, n), compressed.Bytes()...)
		var wire bytes.Buffer
		if err := sendStatusFrame(&wire, body); err != nil {
			t.Fatal(err)
		}
		if _, err := readCompressedNative(bufio.NewReader(&wire), 256, 4096); err == nil {
			t.Fatalf("accepted mismatched declared length %d", n)
		}
	}
}
