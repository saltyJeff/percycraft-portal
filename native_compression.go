package main

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"io"
)

// Keep the translated packet within Minecraft's 21-bit frame length.
const nativeFrameLimit = (1 << 21) - 1

func readCompressedNative(r *bufio.Reader, threshold, max int) ([]byte, error) {
	frame, err := statusFrame(r, uint32(max))
	if err != nil {
		return nil, err
	}
	body := bytes.NewReader(frame)
	n, err := varint(body)
	if err != nil || n > max || body.Len() == 0 {
		return nil, badPacket
	}
	if n == 0 {
		if body.Len() >= threshold {
			return nil, badPacket
		}
		return frame[len(frame)-body.Len():], nil
	}
	if n < threshold {
		return nil, badPacket
	}
	zr, err := zlib.NewReader(body)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	data := make([]byte, n)
	if _, err := io.ReadFull(zr, data); err != nil {
		return nil, err
	}
	var extra [1]byte
	if _, err := io.ReadFull(zr, extra[:]); err != io.EOF || body.Len() != 0 {
		return nil, badPacket
	}
	return data, nil
}

func writeCompressedNative(w io.Writer, data []byte, threshold int, zw *zlib.Writer, buf *bytes.Buffer) error {
	buf.Reset()
	if len(data) < threshold {
		buf.WriteByte(0)
		buf.Write(data)
	} else {
		buf.Write(statusAppendInt(nil, uint32(len(data))))
		zw.Reset(buf)
		if _, err := zw.Write(data); err != nil {
			return err
		}
		if err := zw.Close(); err != nil {
			return err
		}
	}
	if buf.Len() > nativeFrameLimit {
		return badPacket
	}
	return sendStatusFrame(w, buf.Bytes())
}

func compressNativeUpstream(back io.Writer, in *bufio.Reader, threshold int) error {
	var buf bytes.Buffer
	zw, _ := zlib.NewWriterLevel(io.Discard, zlib.BestSpeed)
	for {
		data, err := statusFrame(in, 1<<20)
		if err != nil {
			return err
		}
		if err := writeCompressedNative(back, data, threshold, zw, &buf); err != nil {
			return err
		}
	}
}

func relayNativeDownstream(out io.Writer, in *bufio.Reader, threshold int, transform func([]byte) []byte) error {
	for {
		var data []byte
		var err error
		if threshold >= 0 {
			data, err = readCompressedNative(in, threshold, nativeFrameLimit)
		} else {
			data, err = statusFrame(in, nativeFrameLimit)
		}
		if err != nil {
			return err
		}
		if transform != nil {
			data = transform(data)
		}
		if err := sendStatusFrame(out, data); err != nil {
			return err
		}
	}
}
