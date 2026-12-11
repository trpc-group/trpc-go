//
//
// Tencent is pleased to support the open source community by making tRPC available.
//
// Copyright (C) 2023 Tencent.
// All rights reserved.
//
// If you have downloaded a copy of the tRPC source code from Tencent,
// please note that tRPC source code is licensed under the  Apache 2.0 License,
// A copy of the Apache 2.0 License is included in this file.
//
//

package codec

import (
	"errors"
	"fmt"
	"io"
	"sync/atomic"
)

// DefaultMaxDecompressSize is the default upper bound on the size of a
// decompressed request body.
//
// A compressed frame is already capped at the framer's max frame size, but
// compression ratios of several hundred to one are trivial to produce, so
// without a bound on the expanded output a small request can force an
// allocation orders of magnitude larger than any frame the server agreed to
// accept. This value matches the framer's default so that the frame limit
// remains the effective memory bound for a request, which is what callers of
// the framer already assume. It is repeated here rather than imported because
// the root package imports this one.
const DefaultMaxDecompressSize = 10 * 1024 * 1024

// ErrDecompressTooLarge is returned when decompressing a request body would
// exceed the configured limit.
var ErrDecompressTooLarge = errors.New("decompressed body exceeds max size")

// maxDecompressSize holds the current limit. It is read on every decompression
// so SetMaxDecompressSize can lower or raise it for the whole process.
var maxDecompressSize int64 = DefaultMaxDecompressSize

// MaxDecompressSize returns the current decompression limit in bytes.
func MaxDecompressSize() int64 {
	return atomic.LoadInt64(&maxDecompressSize)
}

// SetMaxDecompressSize overrides the decompression limit for the process.
// A size <= 0 disables the limit, which is not recommended: it restores the
// unbounded expansion this limit exists to prevent.
func SetMaxDecompressSize(size int64) {
	atomic.StoreInt64(&maxDecompressSize, size)
}

// readAllLimited reads r to EOF but fails with ErrDecompressTooLarge once the
// output exceeds limit. It reads at most limit+1 bytes, so a hostile stream
// cannot make it allocate more than that.
func readAllLimited(r io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 {
		return io.ReadAll(r)
	}
	// Read one byte past the limit so an exactly-at-limit body still succeeds.
	buf, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(buf)) > limit {
		return nil, fmt.Errorf("%w: limit is %d bytes", ErrDecompressTooLarge, limit)
	}
	return buf, nil
}

// Compressor is body compress and decompress interface.
type Compressor interface {
	Compress(in []byte) (out []byte, err error)
	Decompress(in []byte) (out []byte, err error)
}

// CompressType is the mode of body compress or decompress.
const (
	CompressTypeNoop = iota
	CompressTypeGzip
	CompressTypeSnappy
	CompressTypeZlib
	CompressTypeStreamSnappy
	CompressTypeBlockSnappy
	CompressTypeStreamLZ4
	CompressTypeBlockLZ4
)

var compressors = make(map[int]Compressor)

// RegisterCompressor register a specific compressor, which will
// be called by init function defined in third package.
func RegisterCompressor(compressType int, s Compressor) {
	compressors[compressType] = s
}

// GetCompressor returns a specific compressor by type.
func GetCompressor(compressType int) Compressor {
	return compressors[compressType]
}

// Compress returns the compressed data, the data is compressed
// by a specific compressor.
func Compress(compressorType int, in []byte) ([]byte, error) {
	// Explicitly check for noop to avoid accessing the map.
	if compressorType == CompressTypeNoop {
		return in, nil
	}
	if len(in) == 0 {
		return nil, nil
	}
	compressor := GetCompressor(compressorType)
	if compressor == nil {
		return nil, errors.New("compressor not registered")
	}
	return compressor.Compress(in)
}

// Decompress returns the decompressed data, the data is decompressed
// by a specific compressor.
func Decompress(compressorType int, in []byte) ([]byte, error) {
	// Explicitly check for noop to avoid accessing the map.
	if compressorType == CompressTypeNoop {
		return in, nil
	}
	if len(in) == 0 {
		return nil, nil
	}
	compressor := GetCompressor(compressorType)
	if compressor == nil {
		return nil, errors.New("compressor not registered")
	}
	return compressor.Decompress(in)
}
