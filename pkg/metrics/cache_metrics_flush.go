package metrics

import (
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
)

// FlushCacheValidationMetricsToStorage encodes CAS async validation cache + per-kind validation metrics
// and persists asynchronously as a base_metric (metricsrecording-gated, best-effort).
func FlushCacheValidationMetricsToStorage(sp storage.ObjectStorageProvider, logger logging.Logger) {
	flushCacheValidationMetricsWith(sp, logger, storage.EncodeCacheMetricsForPersistence)
}

func flushCacheValidationMetricsWith(
	sp storage.ObjectStorageProvider,
	logger logging.Logger,
	encodeFn func() ([]byte, storage.CacheMetricsEncodeMeta, error),
) {
	FlushMetricsIfReady(sp, logger, func(l logging.Logger) {
		data, meta, err := encodeFn()
		if err != nil {
			logging.Fluent(l).Warn("Failed to encode CAS cache metrics for persistence").
				WithError(err).
				Log()
			return
		}
		PersistCacheValidationMetricsJSONAsync(sp, data, l, meta)
	})
}
