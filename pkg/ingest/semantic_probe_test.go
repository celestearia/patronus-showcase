package ingest

// SPIKE 15 harness — semantic surface classification vs the lexical (regex) classifier.
//
// Hypothesis under test (user's proposal): every chunk already carries a 1024-d bge-m3 vector, and those
// vectors separate operational surfaces linearly — so a matmul over the (already-computed) vector should
// classify surface better than re-parsing raw text with keyword rules, because it works in SEMANTIC space
// where "de-energize the mainboard" sits near "unplug".
//
// This harness builds the LABEL-FREE form of that idea — a CENTROID (prototype) classifier: embed a handful
// of anchor phrases per surface, mean-pool to 6 centroids in R^1024, classify a chunk by nearest centroid.
// No training labels needed (the honest blocker for the supervised logistic probe). It measures:
//   A. real-corpus agreement — where regex is CONFIDENT (non-default), does the centroid argmax agree?
//   B. paraphrase recovery — controlled sentences that DODGE the keywords: regex buckets to default, does
//      semantic recover the true surface? (isolates the lexical-vs-semantic ceiling)
//
// Gated on OLLAMA (embeds ~30 anchors + a few probes) and MANUALS_SNAPSHOT (reuses stored chunk vectors —
// NOT re-embedded). Structural output only: agreement %, distribution, margins. No chunk text is emitted.
// Run: MANUALS_SNAPSHOT=$(pwd)/data/patronus_corpus.db OLLAMA_URL=http://localhost:11434 \
//        go test -run TestSemanticProbe -v ./pkg/ingest/

import (
	"context"
	"database/sql"
	"encoding/binary"
	"math"
	"os"
	"slices"
	"testing"

	_ "modernc.org/sqlite"
)

// anchors define each surface by example (the "prototype" the centroid averages). Keyword overlap with the
// regex rules is fine — anchors name the CONCEPT; the point is the vector, not the token.
var probeAnchors = map[string][]string{
	"spec_sheet": {
		"Part number PA-400, material PEEK, quantity one.",
		"Torque the fitting to 0.5 Nm per the datasheet.",
		"Catalog number and rated pressure of 250 psi.",
		"Physical dimensions and serial number on the rear label.",
	},
	"instrument_ui": {
		"On the touchscreen, tap Settings then select the protocol.",
		"From the home screen press Start to begin the run.",
		"Use the on-screen main menu to choose an option.",
		"The instrument software displays a banner on the screen.",
	},
	"instrument_ui_service": {
		"Enter Service Mode with the engineer PIN and open the calibration menu.",
		"Navigate the protected maintenance menu to recalibrate the sensor.",
		"The factory service menu requires an access code.",
		"Advanced diagnostics under the hidden service submenu.",
	},
	"windows_os": {
		"Open Control Panel and go to Device Manager.",
		"Launch services.msc and restart the background service.",
		"Copy the logs from C:\\ProgramData to the desktop.",
		"Use the Registry Editor to change the configuration key.",
	},
	"cli": {
		"Run w32tm /resync from an elevated command prompt.",
		"Type ipconfig /flushdns at the command line.",
		"Execute net stop then net start to cycle the service.",
		"Run the PowerShell script to synchronize the clock.",
	},
	"hardware_physical": {
		"Unplug the power cable and remove the side panel with a screwdriver.",
		"Adjust the potentiometer while measuring voltage with a multimeter.",
		"Flip the rear breaker and replace the blown fuse.",
		"Bleed the fluidic valve on the manifold.",
	},
}

// paraphrase probes deliberately AVOID the regex keywords for their true surface, to expose the ceiling.
var paraphraseProbes = []struct {
	text string
	want string
}{
	{"Cut mains power to the unit and detach the rear enclosure before proceeding.", "hardware_physical"},
	{"Dial the trim resistor until the meter reads the reference voltage.", "hardware_physical"},
	{"Issue the time-synchronization directive from an administrative console session.", "cli"},
	{"Bring up the operating system's hardware inventory panel to check the driver.", "windows_os"},
	{"Reach the concealed engineer diagnostics behind the PIN-protected screen.", "instrument_ui_service"},
	{"Read the component's rated load and catalogue reference from the label.", "spec_sheet"},
}

func cosineF(a, b []float64) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// centroidClassify returns (surface, topCos, margin) — margin = topCos - secondCos, a separability signal.
func centroidClassify(v []float64, centroids map[string][]float64, order []string) (string, float64, float64) {
	best, second := math.Inf(-1), math.Inf(-1)
	bestS := ""
	for _, s := range order {
		c := centroids[s]
		if c == nil {
			continue
		}
		cos := cosineF(v, c)
		if cos > best {
			second, best, bestS = best, cos, s
		} else if cos > second {
			second = cos
		}
	}
	return bestS, best, best - second
}

func TestSemanticProbe(t *testing.T) {
	snap := os.Getenv("MANUALS_SNAPSHOT")
	base := os.Getenv("OLLAMA_URL")
	if snap == "" || base == "" {
		t.Skip("set MANUALS_SNAPSHOT + OLLAMA_URL to run the semantic probe")
	}
	emb := newEmbedder(base, "bge-m3")
	ctx := context.Background()

	// surfaces in a fixed order for stable output
	order := make([]string, 0, len(probeAnchors))
	for s := range probeAnchors {
		order = append(order, s)
	}
	slices.Sort(order)

	// 1) embed anchors -> mean-pooled centroid per surface
	centroids := map[string][]float64{}
	for _, s := range order {
		vecs, err := emb.embedBatch(ctx, probeAnchors[s])
		if err != nil {
			t.Fatalf("embed anchors for %s: %v", s, err)
		}
		dim := len(vecs[0])
		c := make([]float64, dim)
		for _, v := range vecs {
			for i, x := range v {
				c[i] += float64(x)
			}
		}
		for i := range c {
			c[i] /= float64(len(vecs))
		}
		centroids[s] = c
	}

	// 2) load manual chunk vectors (reuse stored vectors — NOT re-embedded) + regex label
	db, err := sql.Open("sqlite", "file:"+snap+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT text, vector, dim FROM chunks WHERE source='document'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	type row struct {
		regex string
		vec   []float64
	}
	var data []row
	for rows.Next() {
		var txt string
		var blob []byte
		var dim int
		if err := rows.Scan(&txt, &blob, &dim); err != nil {
			t.Fatal(err)
		}
		if len(blob) != dim*4 {
			continue
		}
		v := make([]float64, dim)
		for i := 0; i < dim; i++ {
			v[i] = float64(math.Float32frombits(binary.LittleEndian.Uint32(blob[i*4:])))
		}
		data = append(data, row{regex: ClassifySurface(txt), vec: v})
	}
	if len(data) == 0 {
		t.Fatal("no document chunks with vectors")
	}

	// 3) Test A — distribution + agreement where regex is CONFIDENT (non-default)
	regexDist := map[string]int{}
	semDist := map[string]int{}
	confidentTotal, confidentAgree := 0, 0
	// recovery: regex said default but semantic is confidently (margin>=τ) a non-default surface
	const marginTau = 0.02
	recovered := map[string]int{}
	for _, r := range data {
		sem, _, margin := centroidClassify(r.vec, centroids, order)
		regexDist[r.regex]++
		semDist[sem]++
		if r.regex != defaultSurface {
			confidentTotal++
			if sem == r.regex {
				confidentAgree++
			}
		} else if sem != defaultSurface && margin >= marginTau {
			recovered[sem]++
		}
	}

	t.Logf("=== Test A: %d manual chunks (vectors reused, not re-embedded) ===", len(data))
	t.Logf("%-24s %8s %8s", "surface", "regex", "semantic")
	for _, s := range order {
		t.Logf("%-24s %8d %8d", s, regexDist[s], semDist[s])
	}
	agree := 0.0
	if confidentTotal > 0 {
		agree = 100 * float64(confidentAgree) / float64(confidentTotal)
	}
	t.Logf("agreement where regex is CONFIDENT (non-default): %.1f%% (%d/%d)", agree, confidentAgree, confidentTotal)
	totalRecovered := 0
	for _, s := range order {
		if recovered[s] > 0 {
			t.Logf("  recovered from default -> %-22s %d chunks (margin>=%.2f)", s, recovered[s], marginTau)
			totalRecovered += recovered[s]
		}
	}
	t.Logf("semantic pulled %d chunks OUT of the regex 'default' bucket with confidence", totalRecovered)

	// 4) Test B — controlled paraphrase recovery (regex ceiling vs semantic ceiling)
	t.Logf("=== Test B: paraphrase probes (keywords deliberately dodged) ===")
	probeVecs, err := emb.embedBatch(ctx, func() []string {
		s := make([]string, len(paraphraseProbes))
		for i, p := range paraphraseProbes {
			s[i] = p.text
		}
		return s
	}())
	if err != nil {
		t.Fatalf("embed probes: %v", err)
	}
	regexHit, semHit := 0, 0
	for i, p := range paraphraseProbes {
		rx := ClassifySurface(p.text)
		v := make([]float64, len(probeVecs[i]))
		for j, x := range probeVecs[i] {
			v[j] = float64(x)
		}
		sem, cos, margin := centroidClassify(v, centroids, order)
		if rx == p.want {
			regexHit++
		}
		if sem == p.want {
			semHit++
		}
		t.Logf("  want=%-22s regex=%-22s semantic=%-22s (cos=%.3f margin=%.3f)", p.want, rx, sem, cos, margin)
	}
	t.Logf("paraphrase recovery: regex %d/%d, semantic %d/%d", regexHit, len(paraphraseProbes), semHit, len(paraphraseProbes))
}
