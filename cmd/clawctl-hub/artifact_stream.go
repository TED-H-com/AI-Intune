package main

import (
	"errors"
	"io"
	"net/http"
	"time"
)

const artifactStreamChunkBytes = 1 << 20
const artifactStreamChunkWindow = 60 * time.Second

// streamArtifact copies src to w. Every chunk gets its own write window: a
// download lasts as long as the client keeps reading and ends within one
// window once it stops.
func streamArtifact(w http.ResponseWriter, src io.Reader) (int64, error) {
	return streamArtifactChunks(w, src, artifactStreamChunkBytes, artifactStreamChunkWindow)
}

func streamArtifactChunks(w http.ResponseWriter, src io.Reader, chunk int64, window time.Duration) (int64, error) {
	rc := http.NewResponseController(w)
	var total int64
	for {
		err := rc.SetWriteDeadline(time.Now().Add(window))
		if err != nil && !errors.Is(err, http.ErrNotSupported) {
			return total, err
		}
		n, err := io.CopyN(w, src, chunk)
		total += n
		if errors.Is(err, io.EOF) {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}
