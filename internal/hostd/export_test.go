package hostd

import "time"

// SetListenRetry shortens listenRetry for one test.
func SetListenRetry(d time.Duration) func() {
	old := listenRetry
	listenRetry = d
	return func() { listenRetry = old }
}
