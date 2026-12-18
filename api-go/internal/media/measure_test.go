package media

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestMeasureMaxDimensionsCover is opt-in (MEDIA_MEASURE=1). It prepares the largest cover the limits allow, MaxSide by
// MaxPixels/MaxSide pixels (4000 by 2000, 8,000,000 pixels), from a flat PNG well under the 5 MiB file limit, and logs
// the time and the bytes allocated by the preparation. Run it on the target machine:
// MEDIA_MEASURE=1 go test -tags nodynamic -run MeasureMax -v ./internal/media/
func TestMeasureMaxDimensionsCover(t *testing.T) {
	if os.Getenv("MEDIA_MEASURE") != "1" {
		t.Skip("set MEDIA_MEASURE=1 to measure the largest allowed cover")
	}
	data := pngFixture(t, MaxSide, MaxPixels/MaxSide)
	require.LessOrEqual(t, len(data), MaxFileBytes, "the fixture must be a legal upload")
	svc, _ := newTestService(t, DefaultConcurrency)

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	p, err := svc.Prepare(context.Background(), TargetPost, data)
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	require.NoError(t, err)

	t.Logf("upload=%d bytes, webp=%d bytes, prepare=%s, total allocated=%d MiB, heap in use after=%d MiB",
		len(data), len(p.WebP), elapsed, (after.TotalAlloc-before.TotalAlloc)>>20, after.HeapInuse>>20)
}
