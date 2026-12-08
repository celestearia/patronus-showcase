//go:build deployment_local

package taxonomy

import _ "embed"

// This build serves the git-ignored local overlay taxonomy (see pkg/deployment/active_local.go). A missing
// overlay file is a compile error under this tag, never a silent fallback to the placeholder.

//go:embed data/instruments.local.json
var activeInstrumentsJSON []byte

//go:embed data/parts.local.json
var activePartsJSON []byte

//go:embed data/part_figures.local.json
var activePartFiguresJSON []byte
