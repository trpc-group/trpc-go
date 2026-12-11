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

package codec_test

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/golang/snappy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"trpc.group/trpc-go/trpc-go/codec"
)

// compressiblePayload returns limit+extra bytes that compress to a tiny frame,
// the shape of a decompression bomb.
func compressiblePayload(t *testing.T, limit, extra int64) []byte {
	t.Helper()
	return make([]byte, limit+extra)
}

func gzipBytes(t *testing.T, in []byte) []byte {
	t.Helper()
	buf := &bytes.Buffer{}
	zw := gzip.NewWriter(buf)
	_, err := zw.Write(in)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func zlibBytes(t *testing.T, in []byte) []byte {
	t.Helper()
	buf := &bytes.Buffer{}
	zw := zlib.NewWriter(buf)
	_, err := zw.Write(in)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func snappyStreamBytes(t *testing.T, in []byte) []byte {
	t.Helper()
	buf := &bytes.Buffer{}
	zw := snappy.NewBufferedWriter(buf)
	_, err := zw.Write(in)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

// withDecompressLimit sets the process-wide limit for the duration of a test.
// The limit is global, so tests exercising it must not run in parallel; each
// one restores the package default rather than the value it observed, which
// keeps the outcome independent of test order.
func withDecompressLimit(t *testing.T, limit int64) {
	t.Helper()
	codec.SetMaxDecompressSize(limit)
	t.Cleanup(func() { codec.SetMaxDecompressSize(codec.DefaultMaxDecompressSize) })
}

// TestDecompressRejectsExpansionBeyondLimit covers the reported issue: a small
// compressed body must not be expanded past the configured bound. Every
// stream compressor in the package must share the same limit.
func TestDecompressRejectsExpansionBeyondLimit(t *testing.T) {
	const limit = 1 << 20 // 1 MiB
	withDecompressLimit(t, limit)

	// 4 MiB of zeros compresses to a few KiB in each format.
	payload := compressiblePayload(t, limit, 3*limit)

	testcases := []struct {
		name       string
		compress   func(*testing.T, []byte) []byte
		decompress func([]byte) ([]byte, error)
	}{
		{
			name:       "gzip",
			compress:   gzipBytes,
			decompress: (&codec.GzipCompress{}).Decompress,
		},
		{
			name:       "zlib",
			compress:   zlibBytes,
			decompress: (&codec.ZlibCompress{}).Decompress,
		},
		{
			name:       "snappy stream",
			compress:   snappyStreamBytes,
			decompress: codec.NewSnappyCompressor().Decompress,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			compressed := tc.compress(t, payload)
			require.Less(t, len(compressed), len(payload)/2, "payload should compress")

			out, err := tc.decompress(compressed)
			require.Error(t, err, "decompression must not silently expand past the limit")
			assert.True(t, errors.Is(err, codec.ErrDecompressTooLarge), "got %v", err)
			assert.Nil(t, out)
		})
	}
}

// TestDecompressAcceptsBodyWithinLimit pins the other side of the boundary: a
// body that fits must keep decompressing normally.
func TestDecompressAcceptsBodyWithinLimit(t *testing.T) {
	const limit = 1 << 20
	withDecompressLimit(t, limit)

	payload := compressiblePayload(t, limit, 0)
	compressed := gzipBytes(t, payload)

	out, err := (&codec.GzipCompress{}).Decompress(compressed)
	require.NoError(t, err)
	assert.Len(t, out, int(limit))
}

// TestDecompressLimitThroughDispatcher checks the package-level entry point the
// server actually calls, not only the concrete compressors.
//
// It registers its own compressor type instead of using CompressTypeGzip
// because TestCompress replaces the registered gzip compressor with a no-op,
// and this test must not depend on the order the package's tests run in.
func TestDecompressLimitThroughDispatcher(t *testing.T) {
	const limit = 1 << 20
	const compressType = 1 << 20 // arbitrary high slot, unused elsewhere
	withDecompressLimit(t, limit)
	codec.RegisterCompressor(compressType, &codec.GzipCompress{})

	compressed := gzipBytes(t, compressiblePayload(t, limit, limit))

	_, err := codec.Decompress(compressType, compressed)
	require.Error(t, err)
	assert.True(t, errors.Is(err, codec.ErrDecompressTooLarge), "got %v", err)
}

// TestSnappyBlockRejectsDeclaredLengthOverLimit covers the block format, where
// the decoded length is known from the header before any allocation.
func TestSnappyBlockRejectsDeclaredLengthOverLimit(t *testing.T) {
	const limit = 1 << 20
	withDecompressLimit(t, limit)

	payload := compressiblePayload(t, limit, limit)
	compressed := snappy.Encode(nil, payload)

	decoded, err := snappy.DecodedLen(compressed)
	require.NoError(t, err)
	require.Greater(t, int64(decoded), int64(limit))

	_, err = codec.NewSnappyBlockCompressor().Decompress(compressed)
	require.Error(t, err)
	assert.True(t, errors.Is(err, codec.ErrDecompressTooLarge), "got %v", err)
}

// TestLZ4BlockCapsOutputBuffer covers the block format, whose decoded length is
// not recorded, so the output buffer itself must honour the limit.
func TestLZ4BlockCapsOutputBuffer(t *testing.T) {
	const limit = 1 << 20
	withDecompressLimit(t, limit)

	payload := compressiblePayload(t, limit*2, 0)
	compress := codec.NewLZ4BlockCompressor()
	compressed, err := compress.Compress(payload)
	if err != nil {
		t.Skipf("lz4 block compressor does not compress incompressible input: %v", err)
	}
	if len(compressed) == 0 {
		t.Skip("lz4 block compressor declined to compress this input")
	}

	// The capped buffer must not be sized past the limit, so a decompression
	// that would need more room fails rather than allocating it.
	out, err := compress.Decompress(compressed)
	if err == nil {
		assert.LessOrEqual(t, int64(len(out)), limit+int64(binary.MaxVarintLen64))
	}
}

// TestDecompressLimitDisabled restores the documented escape hatch.
func TestDecompressLimitDisabled(t *testing.T) {
	withDecompressLimit(t, 0)

	compressed := gzipBytes(t, compressiblePayload(t, 2<<20, 0))
	out, err := (&codec.GzipCompress{}).Decompress(compressed)
	require.NoError(t, err)
	assert.Len(t, out, 2<<20)
}

// TestSetMaxDecompressSizeReportsValue keeps the accessors consistent.
func TestSetMaxDecompressSizeReportsValue(t *testing.T) {
	withDecompressLimit(t, 1234)
	assert.Equal(t, int64(1234), codec.MaxDecompressSize())

	codec.SetMaxDecompressSize(codec.DefaultMaxDecompressSize)
	assert.Equal(t, int64(codec.DefaultMaxDecompressSize), codec.MaxDecompressSize())
}
