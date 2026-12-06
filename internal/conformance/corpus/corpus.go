// Package corpus holds the recorded answers of the upstream planner. It exists apart from
// package conformance so that the recorder, which writes the file, does not have to embed it.
package corpus

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"sync"

	"github.com/7mind/gore/internal/conformance"
)

//go:embed distage-1.2.25.txt.gz
var packed []byte

var load = sync.OnceValues(func() (*conformance.Corpus, error) {
	zr, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return conformance.ParseCorpus(zr)
})

// Load returns the corpus recorded from distage-core 1.2.25. The result is shared: do not modify it.
func Load() (*conformance.Corpus, error) { return load() }
