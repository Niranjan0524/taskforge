package redisStore

import (
	"testing"
	"time"
)

func TestPriorityAndBackoff(t *testing.T) {
	now := time.Now()
	if priorityScore(5, now.Add(time.Hour)) <= priorityScore(4, now) {
		t.Fatal("priority should dominate age")
	}
	if priorityScore(5, now) <= priorityScore(5, now.Add(time.Millisecond)) {
		t.Fatal("older same-priority task should win")
	}
	for i := 1; i <= 10; i++ {
		base := time.Duration(1<<min(i-1, 4)) * time.Second
		delay := retryDelay(i)
		if delay < base || delay >= base+250*time.Millisecond {
			t.Fatalf("retry %d delay %v outside bound", i, delay)
		}
	}
}
