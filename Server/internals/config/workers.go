package config

import (
	"fmt"
	"os"
	"strconv"
)

// WorkerCount allows an API process to run without embedded workers (0).
// The standalone worker process requires at least one worker.
func WorkerCount(allowZero bool) (int, error) {
	v := os.Getenv("WORKER_COUNT")
	if v == "" {
		return 2, nil
	}
	count, err := strconv.Atoi(v)
	minimum := 1
	if allowZero {
		minimum = 0
	}
	if err != nil || count < minimum || count > 100 {
		return 0, fmt.Errorf("WORKER_COUNT must be between %d and 100", minimum)
	}
	return count, nil
}
