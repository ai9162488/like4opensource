package netx

import (
	"fmt"
	"math/rand"
)

// uaPool holds current Chrome-on-Windows user agents.
var uaPool = func() []string {
	out := make([]string, 0, 20)
	for v := 120; v < 140; v++ {
		out = append(out, fmt.Sprintf(
			"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%d.0.0.0 Safari/537.36", v))
	}
	return out
}()

// PickBrowserUA returns a random browser user agent; a nil r uses the global source.
func PickBrowserUA(r *rand.Rand) string {
	if r == nil {
		return uaPool[rand.Intn(len(uaPool))]
	}
	return uaPool[r.Intn(len(uaPool))]
}
