package transceiver

import (
	"regexp"
	"sync"
)

const maxCachedRegexps = 512

var (
	regexpCacheMu sync.RWMutex
	regexpCache   = make(map[string]*regexp.Regexp)
)

func getCachedRegexp(pattern string) (*regexp.Regexp, error) {
	regexpCacheMu.RLock()
	re, ok := regexpCache[pattern]
	regexpCacheMu.RUnlock()
	if ok {
		return re, nil
	}

	compiled, err := regexp.Compile(pattern)
	if err != nil {
		// Never cache compilation errors so invalid patterns cannot pollute or evict valid entries.
		return nil, err
	}

	regexpCacheMu.Lock()
	if existing, found := regexpCache[pattern]; found {
		regexpCacheMu.Unlock()
		return existing, nil
	}
	if len(regexpCache) >= maxCachedRegexps {
		regexpCache = make(map[string]*regexp.Regexp, maxCachedRegexps)
	}
	regexpCache[pattern] = compiled
	regexpCacheMu.Unlock()
	return compiled, nil
}
