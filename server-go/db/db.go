package db

import (
	"context"
	"fmt"
	"log/slog"

	"bbflow-server/config"

	"github.com/jackc/pgx/v5/pgxpool"
)

var Pool *pgxpool.Pool

func Init() error {
	cfg := config.AppConfig.DB
	connStr := fmt.Sprintf("postgres://%s:%s@%s:%d/%s",
		cfg.User, cfg.Password, cfg.Host, cfg.Port, cfg.Database)

	var err error
	Pool, err = pgxpool.New(context.Background(), connStr)
	if err != nil {
		return fmt.Errorf("unable to connect to database: %w", err)
	}

	if err := Pool.Ping(context.Background()); err != nil {
		return fmt.Errorf("unable to ping database: %w", err)
	}

	slog.Info("connected to database")

	if err := initTables(); err != nil {
		return err
	}

	return nil
}

func initTables() error {
	ctx := context.Background()

	// Users table
	_, err := Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS users (
			id SERIAL PRIMARY KEY,
			openid TEXT UNIQUE NOT NULL,
			nickname TEXT,
			avatar_url TEXT,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create users table: %w", err)
	}

	// Blood pressure records table (new installs use TIMESTAMPTZ directly)
	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS bp_records (
			id SERIAL PRIMARY KEY,
			user_id TEXT NOT NULL,
			systolic INTEGER NOT NULL,
			diastolic INTEGER NOT NULL,
			heart_rate INTEGER,
			measured_at TIMESTAMPTZ NOT NULL,
			tags TEXT,
			note TEXT,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY(user_id) REFERENCES users(openid)
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create bp_records table: %w", err)
	}

	// Safely convert legacy bp_records.measured_at from timestamp without time zone to TIMESTAMPTZ (assuming UTC)
	var measuredAtType string
	err = Pool.QueryRow(ctx, `
		SELECT data_type FROM information_schema.columns
		WHERE table_schema = current_schema()
		  AND table_name = 'bp_records'
		  AND column_name = 'measured_at'
	`).Scan(&measuredAtType)
	if err == nil && measuredAtType == "timestamp without time zone" {
		_, err = Pool.Exec(ctx, `
			ALTER TABLE bp_records
			ALTER COLUMN measured_at TYPE TIMESTAMPTZ
			USING measured_at AT TIME ZONE 'UTC'
		`)
		if err != nil {
			slog.Warn("failed to migrate bp_records.measured_at to TIMESTAMPTZ", "error", err)
		} else {
			slog.Info("migrated bp_records.measured_at from timestamp without time zone to TIMESTAMPTZ")
		}
	}

	// OCR logs table
	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS ocr_logs (
			id SERIAL PRIMARY KEY,
			user_id TEXT NOT NULL,
			image_path TEXT,
			raw_result TEXT,
			parsed_result TEXT,
			status TEXT,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY(user_id) REFERENCES users(openid)
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create ocr_logs table: %w", err)
	}

	// Feedbacks / feature requests table
	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS feedbacks (
			id SERIAL PRIMARY KEY,
			user_id TEXT NOT NULL,
			type TEXT NOT NULL,
			content TEXT NOT NULL,
			contact TEXT,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY(user_id) REFERENCES users(openid)
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create feedbacks table: %w", err)
	}

	// Share tokens table
	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS share_tokens (
			token TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			time_range TEXT NOT NULL,
			share_future_data BOOLEAN DEFAULT TRUE,
			expires_at TIMESTAMP,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY(user_id) REFERENCES users(openid)
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create share_tokens table: %w", err)
	}

	// --- Users additional columns ---
	for _, col := range []struct{ name, def string }{
		{"is_admin", "BOOLEAN DEFAULT FALSE"},
		{"ui_mode", "TEXT DEFAULT 'standard'"},
		{"subscribe_quota", "INTEGER DEFAULT 0"},
	} {
		_, err = Pool.Exec(ctx, fmt.Sprintf(
			`ALTER TABLE users ADD COLUMN IF NOT EXISTS %s %s`, col.name, col.def))
		if err != nil {
			return fmt.Errorf("failed to add users.%s column: %w", col.name, err)
		}
	}

	// --- OCR reliability columns ---
	for _, col := range []struct{ name, def string }{
		{"record_id", "INTEGER"},
		{"final_result", "TEXT"},
		{"confidence_score", "REAL"},
		{"extraction_strategy", "TEXT"},
		{"verification_status", "TEXT DEFAULT 'auto_accepted'"},
		{"user_corrected_values", "JSONB"},
	} {
		_, err = Pool.Exec(ctx, fmt.Sprintf(
			`ALTER TABLE ocr_logs ADD COLUMN IF NOT EXISTS %s %s`, col.name, col.def))
		if err != nil {
			slog.Warn("failed to add ocr_logs column", "column", col.name, "error", err)
		}
	}

	// --- Share security & profile columns ---
	for _, col := range []struct{ name, def string }{
		{"is_revoked", "BOOLEAN DEFAULT FALSE"},
		{"revoked_at", "TIMESTAMP"},
		{"access_count", "INTEGER DEFAULT 0"},
		{"last_accessed_at", "TIMESTAMP"},
		{"profile_id", "INTEGER"},
		{"remark", "TEXT DEFAULT ''"},
	} {
		_, err = Pool.Exec(ctx, fmt.Sprintf(
			`ALTER TABLE share_tokens ADD COLUMN IF NOT EXISTS %s %s`, col.name, col.def))
		if err != nil {
			slog.Warn("failed to add share_tokens column", "column", col.name, "error", err)
		}
	}
	if _, err = Pool.Exec(ctx, `ALTER TABLE share_tokens ALTER COLUMN expires_at DROP NOT NULL`); err != nil {
		slog.Warn("failed to drop NOT NULL on share_tokens.expires_at", "error", err)
	}

	// --- Share access audit log ---
	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS share_access_logs (
			id SERIAL PRIMARY KEY,
			token TEXT NOT NULL,
			accessor_ip TEXT,
			user_agent TEXT,
			accessed_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create share_access_logs table: %w", err)
	}

	// --- Medications table ---
	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS medications (
			id SERIAL PRIMARY KEY,
			user_id TEXT NOT NULL,
			name TEXT NOT NULL,
			dosage TEXT,
			frequency TEXT,
			reminder_time TEXT,
			is_active BOOLEAN DEFAULT TRUE,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY(user_id) REFERENCES users(openid)
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create medications table: %w", err)
	}

	// --- Medication additional columns (add schedule_times without default first so existing rows backfill from reminder_time) ---
	for _, col := range []struct{ name, def string }{
		{"profile_id", "INTEGER"},
		{"brand_name", "TEXT DEFAULT ''"},
		{"schedule_times", "TEXT"},
	} {
		_, err = Pool.Exec(ctx, fmt.Sprintf(
			`ALTER TABLE medications ADD COLUMN IF NOT EXISTS %s %s`, col.name, col.def))
		if err != nil {
			slog.Warn("failed to add medications column", "column", col.name, "error", err)
		}
	}

	// Backfill schedule_times from reminder_time when empty/null
	_, err = Pool.Exec(ctx, `
		UPDATE medications
		SET schedule_times = CASE
			WHEN COALESCE(TRIM(reminder_time), '') <> '' THEN json_build_array(TRIM(reminder_time))::text
			ELSE '["08:00"]'
		END
		WHERE schedule_times IS NULL OR TRIM(schedule_times) = '' OR TRIM(schedule_times) = '[]'
	`)
	if err != nil {
		slog.Warn("failed to backfill medications.schedule_times", "error", err)
	}
	_, _ = Pool.Exec(ctx, `ALTER TABLE medications ALTER COLUMN schedule_times SET DEFAULT '["08:00"]'`)

	// --- Medication logs table ---
	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS medication_logs (
			id SERIAL PRIMARY KEY,
			medication_id INTEGER NOT NULL,
			user_id TEXT NOT NULL,
			taken_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			skipped BOOLEAN DEFAULT FALSE,
			note TEXT,
			FOREIGN KEY(medication_id) REFERENCES medications(id),
			FOREIGN KEY(user_id) REFERENCES users(openid)
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create medication_logs table: %w", err)
	}

	for _, col := range []struct{ name, def string }{
		{"profile_id", "INTEGER"},
		{"planned_date", "TEXT DEFAULT ''"},
		{"planned_slot", "TEXT DEFAULT ''"},
	} {
		_, err = Pool.Exec(ctx, fmt.Sprintf(
			`ALTER TABLE medication_logs ADD COLUMN IF NOT EXISTS %s %s`, col.name, col.def))
		if err != nil {
			slog.Warn("failed to add medication_logs column", "column", col.name, "error", err)
		}
	}

	_, err = Pool.Exec(ctx, `
		CREATE UNIQUE INDEX IF NOT EXISTS idx_med_logs_unique_slot
		ON medication_logs (medication_id, planned_date, planned_slot)
		WHERE planned_date <> '' AND planned_slot <> ''
	`)
	if err != nil {
		slog.Warn("failed to create idx_med_logs_unique_slot index", "error", err)
	}

	// --- Family health profiles & remote caregiving tables ---
	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS health_profiles (
			id SERIAL PRIMARY KEY,
			owner_openid TEXT NOT NULL REFERENCES users(openid),
			display_name TEXT NOT NULL DEFAULT '本人',
			relation TEXT NOT NULL DEFAULT 'self',
			birth_year INTEGER,
			target_sys_high INTEGER NOT NULL DEFAULT 135,
			target_dia_high INTEGER NOT NULL DEFAULT 85,
			target_sys_low INTEGER NOT NULL DEFAULT 90,
			target_dia_low INTEGER NOT NULL DEFAULT 60,
			conditions TEXT DEFAULT '[]',
			emergency_phone TEXT DEFAULT '',
			is_default BOOLEAN DEFAULT FALSE,
			created_at TIMESTAMPTZ DEFAULT NOW(),
			updated_at TIMESTAMPTZ DEFAULT NOW()
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create health_profiles table: %w", err)
	}

	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS care_bindings (
			id SERIAL PRIMARY KEY,
			profile_id INTEGER NOT NULL REFERENCES health_profiles(id) ON DELETE CASCADE,
			caregiver_openid TEXT NOT NULL REFERENCES users(openid),
			role TEXT NOT NULL DEFAULT 'viewer',
			created_at TIMESTAMPTZ DEFAULT NOW(),
			UNIQUE(profile_id, caregiver_openid)
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create care_bindings table: %w", err)
	}

	for _, col := range []struct{ name, def string }{
		{"remark", "TEXT DEFAULT ''"},
		{"share_token", "TEXT DEFAULT ''"},
	} {
		_, err = Pool.Exec(ctx, fmt.Sprintf(
			`ALTER TABLE care_bindings ADD COLUMN IF NOT EXISTS %s %s`, col.name, col.def))
		if err != nil {
			slog.Warn("failed to add care_bindings column", "column", col.name, "error", err)
		}
	}
	_, _ = Pool.Exec(ctx, `CREATE INDEX IF NOT EXISTS idx_care_bindings_share_token ON care_bindings (share_token) WHERE share_token <> ''`)

	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS care_invite_codes (
			code TEXT PRIMARY KEY,
			profile_id INTEGER NOT NULL REFERENCES health_profiles(id) ON DELETE CASCADE,
			creator_openid TEXT NOT NULL REFERENCES users(openid),
			role TEXT NOT NULL DEFAULT 'viewer',
			expires_at TIMESTAMPTZ NOT NULL,
			used_by TEXT,
			used_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ DEFAULT NOW()
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create care_invite_codes table: %w", err)
	}

	// --- Support tickets table ---
	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS support_tickets (
			id SERIAL PRIMARY KEY,
			user_id TEXT NOT NULL,
			subject TEXT NOT NULL,
			status TEXT DEFAULT 'open',
			priority TEXT DEFAULT 'normal',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY(user_id) REFERENCES users(openid)
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create support_tickets table: %w", err)
	}

	// --- Support ticket messages ---
	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS ticket_messages (
			id SERIAL PRIMARY KEY,
			ticket_id INTEGER NOT NULL,
			sender_type TEXT NOT NULL,
			content TEXT NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY(ticket_id) REFERENCES support_tickets(id)
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create ticket_messages table: %w", err)
	}

	// --- Analytics events ---
	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS analytics_events (
			id SERIAL PRIMARY KEY,
			user_id TEXT,
			event_type TEXT NOT NULL,
			event_data JSONB,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create analytics_events table: %w", err)
	}

	// --- Data export requests ---
	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS data_exports (
			id SERIAL PRIMARY KEY,
			user_id TEXT NOT NULL,
			format TEXT NOT NULL DEFAULT 'json',
			status TEXT DEFAULT 'pending',
			file_path TEXT,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			completed_at TIMESTAMP,
			FOREIGN KEY(user_id) REFERENCES users(openid)
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create data_exports table: %w", err)
	}

	// --- Idempotency keys ---
	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS idempotency_keys (
			key TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			response_status INTEGER,
			response_body TEXT,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create idempotency_keys table: %w", err)
	}

	// Reminder preference + dispatch log
	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS reminder_prefs (
			user_id TEXT PRIMARY KEY REFERENCES users(openid),
			med_reminders_enabled BOOLEAN DEFAULT FALSE,
			measure_reminders_enabled BOOLEAN DEFAULT FALSE,
			measure_reminder_time TEXT DEFAULT '08:00',
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create reminder_prefs table: %w", err)
	}

	_, err = Pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS reminder_dispatches (
			id SERIAL PRIMARY KEY,
			user_id TEXT NOT NULL,
			medication_id INTEGER,
			reminder_type TEXT NOT NULL,
			dispatch_date DATE NOT NULL,
			dispatch_minute TEXT NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(user_id, medication_id, reminder_type, dispatch_date, dispatch_minute)
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create reminder_dispatches table: %w", err)
	}

	// --- BP records additional columns ---
	for _, col := range []struct{ name, def string }{
		{"profile_id", "INTEGER"},
		{"arm", "TEXT DEFAULT 'unknown'"},
		{"posture", "TEXT DEFAULT 'sitting'"},
		{"updated_at", "TIMESTAMP DEFAULT CURRENT_TIMESTAMP"},
	} {
		_, err = Pool.Exec(ctx, fmt.Sprintf(
			`ALTER TABLE bp_records ADD COLUMN IF NOT EXISTS %s %s`, col.name, col.def))
		if err != nil {
			slog.Warn("failed to add bp_records column", "column", col.name, "error", err)
		}
	}

	// Helpful indexes for profile-scoped queries
	_, _ = Pool.Exec(ctx, `CREATE INDEX IF NOT EXISTS idx_health_profiles_owner ON health_profiles (owner_openid)`)
	_, _ = Pool.Exec(ctx, `CREATE INDEX IF NOT EXISTS idx_care_bindings_caregiver ON care_bindings (caregiver_openid)`)
	_, _ = Pool.Exec(ctx, `CREATE INDEX IF NOT EXISTS idx_bp_records_profile_measured ON bp_records (profile_id, measured_at DESC)`)
	_, _ = Pool.Exec(ctx, `CREATE INDEX IF NOT EXISTS idx_medications_profile ON medications (profile_id)`)

	slog.Info("all tables initialized")
	return nil
}

func Close() {
	if Pool != nil {
		Pool.Close()
	}
}
