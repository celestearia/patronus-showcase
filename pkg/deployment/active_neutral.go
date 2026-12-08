//go:build !deployment_local

package deployment

// Local reports whether this binary was built with a local deployment overlay. This build was not: it
// serves the tracked neutral placeholder (Acme / Arbor), which is what CI and a fresh clone build. The
// gateway logs it at boot, so a real deployment accidentally built without its overlay says so.
const Local = false

var activeVocabularyJSON = neutralVocabularyJSON
