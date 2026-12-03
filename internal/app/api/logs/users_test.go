package alogs

import (
	"mosona-manager/internal/_type"
	"mosona-manager/internal/db"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
)

func TestPopulateUsersDistinguishesSystemAndDeletedAccounts(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	previousDB := db.Db
	db.Db = sqlx.NewDb(database, "postgres")
	t.Cleanup(func() {
		db.Db = previousDB
		_ = database.Close()
	})

	mock.ExpectQuery(regexp.QuoteMeta("SELECT id, username, email, is_admin, created_at FROM users WHERE id IN ($1, $2)")).
		WithArgs(int64(7), int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "username", "email", "is_admin", "created_at"}).
			AddRow(7, "operator", "operator@example.com", false, time.Now()))

	message := "SSH login: user 'root' from 192.0.2.10 (Unknown)"
	logs := []_type.Log{
		{UserID: 0, Message: message},
		{UserID: 7},
		{UserID: 8},
	}
	if err := PopulateUsers(logs); err != nil {
		t.Fatal(err)
	}
	if logs[0].Username != "System" || logs[0].Email != "" || logs[0].Message != message {
		t.Errorf("system log = %+v", logs[0])
	}
	if logs[1].Username != "operator" || logs[1].Email != "operator@example.com" {
		t.Errorf("user log = %+v", logs[1])
	}
	if logs[2].Username != "[Deleted]" || logs[2].Email != "" {
		t.Errorf("deleted user log = %+v", logs[2])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
