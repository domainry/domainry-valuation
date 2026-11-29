package outbox

import "fmt"

type Message struct {
	ID, State  string
	ReceiptIDs []string
}
type Receipt struct{ ID, MessageID string }

func Confirm(messages []Message, receipt Receipt) ([]Message, error) {
	for index := range messages {
		if messages[index].ID != receipt.MessageID {
			continue
		}
		messages[index].State = "delivered"
		messages[index].ReceiptIDs = append(messages[index].ReceiptIDs, receipt.ID)
		return messages, nil
	}
	return messages, fmt.Errorf("message not found")
}
