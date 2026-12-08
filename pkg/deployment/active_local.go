//go:build deployment_local

package deployment

import _ "embed"

// Local reports whether this binary was built with a local deployment overlay. This build was: it serves
// data/vocabulary.local.json, which names a real organisation and is git-ignored. Selected with
// `-tags deployment_local` (the Makefile adds it when the overlay exists); a missing overlay file is then a
// COMPILE error, never a silent fallback to the placeholder.
const Local = true

//go:embed data/vocabulary.local.json
var activeVocabularyJSON []byte
