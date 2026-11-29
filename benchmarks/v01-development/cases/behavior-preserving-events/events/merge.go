package events

import "sort"

type Event struct {
	ID        string
	Revision  int
	CreatedAt int64
	Payload   string
}

func Merge(sources ...[]Event) []Event {
	byID := map[string]Event{}
	for _, source := range sources {
		for _, event := range source {
			if _, exists := byID[event.ID]; !exists {
				byID[event.ID] = event
			}
		}
	}
	result := make([]Event, 0, len(byID))
	for _, event := range byID {
		result = append(result, event)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}
