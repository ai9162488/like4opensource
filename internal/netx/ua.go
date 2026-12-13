package netx

import (
	"fmt"
	"math/rand"
)

// Chrome-on-Windows majors in the pool (current stable and the few before).
const (
	uaMinMajor = 142
	uaMaxMajor = 147
)

// uaPool holds current Chrome-on-Windows user agents. Desktop Chrome sends a
// reduced user agent since version 101: the real build number is replaced by
// "<major>.0.0.0" and Windows 10 and 11 both read "Windows NT 10.0", so this
// is exactly what a real browser of each version sends.
var uaPool = func() []string {
	out := make([]string, 0, uaMaxMajor-uaMinMajor+1)
	for v := uaMinMajor; v <= uaMaxMajor; v++ {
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
