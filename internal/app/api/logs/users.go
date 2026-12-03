package alogs

import (
	"mosona-manager/internal/_type"
	"mosona-manager/internal/db"
)

// PopulateUsers resolves Mosona accounts and labels system-generated log records.
func PopulateUsers(logs []_type.Log) error {
	var userIDs []int64
	for _, record := range logs {
		if record.UserID != 0 {
			userIDs = append(userIDs, record.UserID)
		}
	}
	users, err := db.GetUserByIds(userIDs)
	if err != nil {
		return err
	}

	for i := range logs {
		record := &logs[i]
		user, found := users[record.UserID]
		switch {
		case record.UserID == 0:
			record.Username = "System"
		case !found:
			record.Username = "[Deleted]"
		default:
			record.Username = user.Username
		}
		record.Email = user.Email
	}
	return nil
}
