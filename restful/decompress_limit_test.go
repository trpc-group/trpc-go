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

package restful

import (
	"bytes"
	"compress/gzip"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"trpc.group/trpc-go/trpc-go/codec"
)

// anyBodyLocator decodes the whole request body into the message.
type anyBodyLocator struct{}

func (anyBodyLocator) Body() string                    { return "*" }
func (anyBodyLocator) Locate(ProtoMessage) interface{} { return nil }

// noopSerializer accepts any bytes; the assertion under test is about how much
// body reaches the decoder, not about decoding it.
type noopSerializer struct{}

func (noopSerializer) Marshal(interface{}) ([]byte, error) { return nil, nil }
func (noopSerializer) Unmarshal([]byte, interface{}) error { return nil }
func (noopSerializer) Name() string                        { return "noop" }
func (noopSerializer) ContentType() string                 { return "application/octet-stream" }

// TestTranscodeBodyRejectsExpansionBeyondLimit covers the REST/HTTP path: a
// gzip request body must not be expanded past the decompression limit before
// it reaches the decoder.
func TestTranscodeBodyRejectsExpansionBeyondLimit(t *testing.T) {
	const limit = 1 << 20
	previous := codec.MaxDecompressSize()
	codec.SetMaxDecompressSize(limit)
	t.Cleanup(func() { codec.SetMaxDecompressSize(previous) })

	// 4 MiB of zeros compresses to a few KiB.
	buf := &bytes.Buffer{}
	zw := gzip.NewWriter(buf)
	_, err := zw.Write(make([]byte, 4*limit))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.Less(t, buf.Len(), limit, "the compressed body should be far under the limit")

	tr := &transcoder{body: anyBodyLocator{}}
	err = tr.transcodeBody(nil, bytes.NewReader(buf.Bytes()), &GZIPCompressor{}, noopSerializer{})
	require.Error(t, err)
	require.True(t, errors.Is(err, codec.ErrDecompressTooLarge), "got %v", err)
}

// TestTranscodeBodyAcceptsBodyWithinLimit pins the boundary from the other side.
func TestTranscodeBodyAcceptsBodyWithinLimit(t *testing.T) {
	const limit = 1 << 20
	previous := codec.MaxDecompressSize()
	codec.SetMaxDecompressSize(limit)
	t.Cleanup(func() { codec.SetMaxDecompressSize(previous) })

	buf := &bytes.Buffer{}
	zw := gzip.NewWriter(buf)
	_, err := zw.Write(make([]byte, limit))
	require.NoError(t, err)
	require.NoError(t, zw.Close())

	tr := &transcoder{body: anyBodyLocator{}}
	require.NoError(t, tr.transcodeBody(nil, bytes.NewReader(buf.Bytes()), &GZIPCompressor{}, noopSerializer{}))
}
