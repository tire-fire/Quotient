package checks

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"
)

func TestEvaluateTransferRegex(t *testing.T) {
	for _, tt := range []struct {
		name, body, pattern string
		want                bool
	}{
		{name: "split UTF-8 and invalid byte", body: "é\xff🦊", pattern: `^é\x{FFFD}🦊$`, want: true},
		{name: "empty match on empty body", pattern: `^$`, want: true},
		{name: "requires actual end of body", body: "ready\n", pattern: `ready$`},
		{name: "multiline match", body: "first\nready\nlast", pattern: `(?m)^ready$`, want: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := iotest.OneByteReader(strings.NewReader(tt.body))
			content, err := evaluateTransfer(r, tt.pattern, false)
			require.NoError(t, err)
			require.NoError(t, content.regexErr)
			require.Equal(t, tt.want, content.regexMatched)
		})
	}
}

func TestEvaluateTransferDrains(t *testing.T) {
	for _, tt := range []struct{ name, pattern string }{
		{name: "early match", pattern: `^ready`},
		{name: "early mismatch", pattern: `^missing`},
		{name: "no matcher"},
		{name: "invalid pattern", pattern: `[`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := strings.NewReader("ready\n" + strings.Repeat("rest\n", 32*1024))
			content, err := evaluateTransfer(r, tt.pattern, false)
			require.NoError(t, err)
			if tt.name == "invalid pattern" {
				require.Error(t, content.regexErr)
			}
			require.Zero(t, r.Len(), "transfer did not reach EOF")
		})
	}
}

func TestEvaluateTransferReadError(t *testing.T) {
	for _, tt := range []struct{ name, pattern, hash string }{
		{name: "error after early match", pattern: `^ready`},
		{name: "error is not end of text", pattern: `more$`},
		{name: "invalid regex", pattern: `[`},
		{name: "hash", hash: "configured"},
		{name: "no matcher"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Return the timeout with data, then allow the reader to reach EOF.
			r := iotest.DataErrReader(iotest.TimeoutReader(strings.NewReader("ready and more")))
			_, err := evaluateTransfer(r, tt.pattern, tt.hash != "")
			require.ErrorIs(t, err, iotest.ErrTimeout)
		})
	}
}

func TestEvaluateTransferHash(t *testing.T) {
	const start, end = "head\x00", "\xfftail"
	want := sha256.Sum256([]byte(start + end))
	r := io.MultiReader(strings.NewReader(start), iotest.DataErrReader(strings.NewReader(end)))
	content, err := evaluateTransfer(r, "", true)
	require.NoError(t, err)
	require.Equal(t, hex.EncodeToString(want[:]), content.hash)
}
