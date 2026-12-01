package handlers

import (
	"context"
	"fmt"
	"time"

	"bbflow-server/db"
)

const (
	// Public welfare daily protection limits for all users
	DefaultDailyDataQuota = 30 // per day
	DefaultDailyOCRQuota  = 30 // per day

	// Admin limits (per day)
	AdminDailyDataQuota = 100
	AdminDailyOCRQuota  = 1000
)

func isUserAdmin(ctx context.Context, openid string) (bool, error) {
	var isAdmin bool
	err := db.Pool.QueryRow(ctx, `
		SELECT COALESCE(is_admin, false) FROM users WHERE openid = $1
	`, openid).Scan(&isAdmin)
	if err != nil {
		return false, fmt.Errorf("failed to get user status: %w", err)
	}
	return isAdmin, nil
}

// checkQuota checks if user is within daily anti-abuse protection limits.
// Returns (allowed, used, limit, error)
func checkQuota(ctx context.Context, openid string, quotaType string) (bool, int, int, error) {
	isAdmin, err := isUserAdmin(ctx, openid)
	if err != nil {
		return false, 0, 0, err
	}

	now := time.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())

	var count int
	var limit int

	if quotaType == "data" {
		err = db.Pool.QueryRow(ctx,
			`SELECT COUNT(*) FROM bp_records WHERE user_id = $1 AND created_at >= $2`,
			openid, todayStart).Scan(&count)
		if isAdmin {
			limit = AdminDailyDataQuota
		} else {
			limit = DefaultDailyDataQuota
		}
	} else {
		err = db.Pool.QueryRow(ctx,
			`SELECT COUNT(*) FROM ocr_logs WHERE user_id = $1 AND created_at >= $2`,
			openid, todayStart).Scan(&count)
		if isAdmin {
			limit = AdminDailyOCRQuota
		} else {
			limit = DefaultDailyOCRQuota
		}
	}

	if err != nil {
		return false, 0, 0, fmt.Errorf("failed to count usage: %w", err)
	}

	return count < limit, count, limit, nil
}
