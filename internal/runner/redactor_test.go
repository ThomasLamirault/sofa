package runner_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ThomasLamirault/SoFa/internal/runner"
)

func TestSecretRedactorMasksRawAndJSONEscapedValuesAcrossChunks(t *testing.T) {
	secrets := []string{
		`corp&host-01`,
		`corp<host>`,
		`corp"host`,
		`corp\host`,
	}
	redactor := runner.NewSecretRedactor(secrets)

	stream := strings.Join([]string{
		`raw1=corp&host-01`,
		`json1="corp\u0026host-01"`,
		`raw2=corp<host>`,
		`json2="corp\u003chost\u003e"`,
		`raw3=corp"host`,
		`json3="corp\"host"`,
		`raw4=corp\host`,
		`json4="corp\\host"`,
	}, "\n")

	// Feed in small 3-byte chunks to exercise boundary holding across escaped sequences.
	var out bytes.Buffer
	raw := []byte(stream)
	for i := 0; i < len(raw); i += 3 {
		end := i + 3
		if end > len(raw) {
			end = len(raw)
		}
		out.Write(redactor.Process(raw[i:end]))
	}
	out.Write(redactor.Flush())

	got := out.String()
	for _, forbidden := range []string{
		`corp&host-01`, `corp\u0026host-01`,
		`corp<host>`, `corp\u003chost\u003e`,
		`corp"host`, `corp\"host`,
		`corp\host`, `corp\\host`,
	} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("redactor output leaked %q:\n%s", forbidden, got)
		}
	}
	if strings.Count(got, "[REDACTED]") != 8 {
		t.Fatalf("expected 8 redactions, got %d:\n%s", strings.Count(got, "[REDACTED]"), got)
	}
}
