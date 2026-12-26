package testdiscovery

import "strings"

func loadImpactedRunCache(cachePath, root string) *PassReceiptCache {
	cachePath = strings.TrimSpace(cachePath)
	if cachePath == "" {
		cachePath = DefaultPassReceiptCachePath(root)
	}
	return LoadPassReceiptCache(cachePath)
}
