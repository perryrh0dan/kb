package confluence

import (
	"strings"
	"testing"
)

func TestStructure(t *testing.T) {
	s := stripHTML(`<h2>A &amp; B</h2><table><tr><th>Env</th><th>Team</th></tr><tr><td>Prod</td><td>Ops</td></tr></table><a href="/docs">Details</a><pre>if x:\n  y</pre>`)
	for _, want := range []string{"## A & B", "| Prod | Ops |", "[Details](/docs)", "```"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s: %s", want, s)
		}
	}
}
