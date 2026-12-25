package cache

import (
	"sync"
	"testing"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestCachedScriptConcurrentReuse(t *testing.T) {
	const source = "return 'shared script'"
	scripts := make(chan *redis.Script, 32)
	var workers sync.WaitGroup
	for range cap(scripts) {
		workers.Go(func() { scripts <- cachedScript(source) })
	}
	workers.Wait()
	close(scripts)
	want := cachedScript(source)
	for script := range scripts {
		require.Same(t, want, script)
	}
	require.NotSame(t, want, cachedScript("return 'different script'"))
}
