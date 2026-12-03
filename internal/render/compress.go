package render

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"time"

	"github.com/klauspost/compress/zstd"
)

const (
	MaxCompressedBytes = 1_000_000
	ZstdWindowSize     = 1 << 17
)

// CompressOptions selects between pure-Go zstd and the zstd CLI fallback.
type CompressOptions struct {
	UseCLI  bool
	CLIPath string
}

// CompressFrames concatenates raw RGB888 frames and compresses them with zstd (window 1<<17).
func CompressFrames(frames [][]byte, opts CompressOptions) ([]byte, error) {
	total := 0
	for _, f := range frames {
		total += len(f)
	}
	if total == 0 {
		return nil, fmt.Errorf("no frame data to compress")
	}
	raw := make([]byte, 0, total)
	for _, f := range frames {
		raw = append(raw, f...)
	}

	if opts.UseCLI {
		return compressCLI(raw, opts.CLIPath)
	}
	return compressPureGo(raw)
}

func compressPureGo(raw []byte) ([]byte, error) {
	enc, err := zstd.NewWriter(nil,
		zstd.WithEncoderLevel(zstd.SpeedBestCompression),
		zstd.WithWindowSize(ZstdWindowSize),
	)
	if err != nil {
		return nil, fmt.Errorf("init zstd encoder: %w", err)
	}
	defer enc.Close()

	out := enc.EncodeAll(raw, make([]byte, 0, len(raw)/8))
	if len(out) == 0 || len(out) > MaxCompressedBytes {
		return nil, fmt.Errorf("compressed payload out of range: %d bytes", len(out))
	}
	return out, nil
}

func compressCLI(raw []byte, cliPath string) ([]byte, error) {
	if cliPath == "" {
		cliPath = "zstd"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, cliPath, "-q", "-17", "--long=17", "--stdout")
	cmd.Stdin = bytes.NewReader(raw)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("zstd CLI failed: %w: %s", err, stderr.String())
	}
	out := stdout.Bytes()
	if len(out) == 0 || len(out) > MaxCompressedBytes {
		return nil, fmt.Errorf("zstd CLI payload out of range: %d bytes", len(out))
	}
	return out, nil
}
