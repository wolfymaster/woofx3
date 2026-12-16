package repository

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/wolfymaster/woofx3/db/database"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSettingRepositoryQueryIsAttributedToTheCaller(t *testing.T) {
	var logged bytes.Buffer
	config := logger.Config{SlowThreshold: time.Nanosecond, LogLevel: logger.Info}
	db := openFactDb(t).Session(&gorm.Session{
		Logger: database.NewSlogAdapter(slog.New(slog.NewTextHandler(&logged, nil)), config),
	})
	ctx := database.WithCall(context.Background(), database.Call{Caller: "connectors", RPC: "/twirp/db.SettingService/GetSetting"})

	settings := NewSettingRepository(db)
	if err := settings.UpsertSetting(context.Background(), "present", "value", nil); err != nil {
		t.Fatalf("seed setting: %v", err)
	}
	if _, err := settings.GetSettingByKey(ctx, "present"); err != nil {
		t.Fatalf("GetSettingByKey: %v", err)
	}

	for _, want := range []string{"caller=connectors", "rpc=/twirp/db.SettingService/GetSetting"} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("query log lacks %q:\n%s", want, logged.String())
		}
	}
}
