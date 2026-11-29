package queue

import "fmt"

type Record struct {
	ID         string
	Status     string
	ReceiptIDs []string
}

type Receipt struct {
	ID       string
	RecordID string
}

func Apply(records []Record, receipt Receipt) ([]Record, error) {
	for index := range records {
		if records[index].ID != receipt.RecordID {
			continue
		}
		records[index].Status = "acknowledged"
		records[index].ReceiptIDs = append(records[index].ReceiptIDs, receipt.ID)
		return records, nil
	}
	return records, fmt.Errorf("record not found")
}
