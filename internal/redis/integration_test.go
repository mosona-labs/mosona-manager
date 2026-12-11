//go:build integration

package redis

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"mosona-manager/internal/config"

	goredis "github.com/redis/go-redis/v9"
)

func setupRealRedis(t *testing.T) {
	t.Helper()

	host := os.Getenv("REDIS_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	port := 6379
	if raw := os.Getenv("REDIS_PORT"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			t.Fatalf("invalid REDIS_PORT %q: %v", raw, err)
		}
		port = parsed
	}
	password := os.Getenv("REDIS_PASSWORD")

	prevHost, prevPort, prevPass := config.Conf.RedisHost, config.Conf.RedisPort, config.Conf.RedisPassword
	prevClient := Client
	config.Conf.RedisHost = host
	config.Conf.RedisPort = port
	config.Conf.RedisPassword = password
	Init()
	t.Cleanup(func() {
		if Client != nil {
			_ = Client.Close()
		}
		Client = prevClient
		config.Conf.RedisHost, config.Conf.RedisPort, config.Conf.RedisPassword = prevHost, prevPort, prevPass
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := Client.Ping(ctx).Err(); err != nil {
		t.Fatalf("ping real Redis at %s:%d: %v", host, port, err)
	}
}

func TestRedisSessionsIntegration(t *testing.T) {
	setupRealRedis(t)

	ctx := context.Background()
	uid := time.Now().UnixNano()
	team1Session := fmt.Sprintf("it-s1-%d", uid)
	team2Session := fmt.Sprintf("it-s2-%d", uid)

	t.Cleanup(func() {
		_ = Client.Del(ctx,
			"mosona:session:"+team1Session,
			"mosona:session:"+team2Session,
			fmt.Sprintf("user:sessions:%d", uid),
		).Err()
	})

	if err := Client.Set(ctx, "mosona:session:"+team1Session, encodeSessionForTest(t, uid, 101), time.Minute).Err(); err != nil {
		t.Fatalf("set session 1: %v", err)
	}
	if err := Client.Set(ctx, "mosona:session:"+team2Session, encodeSessionForTest(t, uid, 202), time.Minute).Err(); err != nil {
		t.Fatalf("set session 2: %v", err)
	}
	if err := AddSessionID(ctx, uid, team1Session); err != nil {
		t.Fatalf("AddSessionID 1: %v", err)
	}
	if err := AddSessionID(ctx, uid, team2Session); err != nil {
		t.Fatalf("AddSessionID 2: %v", err)
	}

	exists, err := SessionExists(ctx, team1Session)
	if err != nil || !exists {
		t.Fatalf("SessionExists(team1) = (%v, %v), want (true, nil)", exists, err)
	}

	if err := RemoveUserTeamSessions(ctx, uid, 101); err != nil {
		t.Fatalf("RemoveUserTeamSessions: %v", err)
	}

	exists1, err := SessionExists(ctx, team1Session)
	if err != nil || exists1 {
		t.Fatalf("SessionExists(team1) after revoke = (%v, %v), want (false, nil)", exists1, err)
	}
	exists2, err := SessionExists(ctx, team2Session)
	if err != nil || !exists2 {
		t.Fatalf("SessionExists(team2) after team1 revoke = (%v, %v), want (true, nil)", exists2, err)
	}

	// Verify the user:sessions index also removed team1Session and retained team2Session.
	members, err := Client.SMembers(ctx, fmt.Sprintf("user:sessions:%d", uid)).Result()
	if err != nil && err != goredis.Nil {
		t.Fatalf("SMembers: %v", err)
	}
	if len(members) != 1 || members[0] != team2Session {
		t.Fatalf("indexed sessions = %v, want [%s]", members, team2Session)
	}
}
