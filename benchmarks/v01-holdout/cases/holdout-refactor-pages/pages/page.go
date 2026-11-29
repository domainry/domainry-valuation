package pages

import "fmt"

type Item struct {
	ID        string
	Version   int
	CreatedAt int64
}
type Page struct {
	Items      []Item
	NextCursor string
}

func Build(items []Item, cursor string, limit int) (Page, error) {
	if limit < 0 {
		return Page{}, fmt.Errorf("invalid limit")
	}
	start := 0
	if cursor != "" {
		for index := range items {
			if items[index].ID == cursor {
				start = index + 1
				break
			}
		}
	}
	end := min(len(items), start+limit)
	page := Page{Items: items[start:end]}
	if end < len(items) && len(page.Items) > 0 {
		page.NextCursor = page.Items[len(page.Items)-1].ID
	}
	return page, nil
}
