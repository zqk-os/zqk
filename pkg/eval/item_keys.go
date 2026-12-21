package eval

import "sort"

func sortedItemKeys(keys map[itemKey]bool) []itemKey {
	sortedKeys := make([]itemKey, 0, len(keys))
	for k := range keys {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Slice(sortedKeys, func(i, j int) bool {
		if sortedKeys[i].scenarioID != sortedKeys[j].scenarioID {
			return sortedKeys[i].scenarioID < sortedKeys[j].scenarioID
		}
		return sortedKeys[i].itemID < sortedKeys[j].itemID
	})
	return sortedKeys
}
