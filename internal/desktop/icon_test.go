package desktop

import (
	"bytes"
	"testing"

	"github.com/abbyssoul/q-cast/internal/app"
)

func TestEveryStateHasItsOwnIcon(t *testing.T) {
	for a := app.Absent; a <= app.Problem; a++ {
		for b := a + 1; b <= app.Problem; b++ {
			if bytes.Equal(icon(a), icon(b)) {
				t.Errorf("states %d and %d look the same", a, b)
			}
		}
	}
}
