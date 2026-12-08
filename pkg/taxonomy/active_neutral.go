//go:build !deployment_local

package taxonomy

// This build serves the tracked neutral placeholder taxonomy (see pkg/deployment/active_neutral.go).
var (
	activeInstrumentsJSON = neutralInstrumentsJSON
	activePartsJSON       = neutralPartsJSON
	activePartFiguresJSON = neutralPartFiguresJSON
)
