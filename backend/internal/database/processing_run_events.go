package database

import "gorm.io/gorm"

// Worker, user and scheduler transitions all pass this boundary. Capture the
// worker's timestamp in the same transaction, including the old step on failure.
func applyProcessingRunEvents(db *gorm.DB) error {
	for _, statement := range []string{
		`CREATE TABLE processing_run_events (
			id INTEGER PRIMARY KEY,
			run_id INTEGER NOT NULL REFERENCES episode_processing_runs(id) ON DELETE CASCADE,
			occurred_at DATETIME NOT NULL,
			step TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL,
			attempt INTEGER NOT NULL DEFAULT 0,
			error_code TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX idx_processing_events_run ON processing_run_events(run_id, occurred_at DESC, id DESC)`,
		`CREATE TRIGGER record_processing_run_created AFTER INSERT ON episode_processing_runs BEGIN
			INSERT INTO processing_run_events(run_id, occurred_at, step, kind)
			VALUES (NEW.id, NEW.created_at, NEW.current_step,
				CASE WHEN NEW.previous_run_id IS NOT NULL THEN 'retry_created' ELSE 'created' END);
		END`,
		`CREATE TRIGGER record_processing_run_transition
		AFTER UPDATE OF status, current_step, attempt_count, next_attempt_at ON episode_processing_runs BEGIN
			INSERT INTO processing_run_events(run_id, occurred_at, step, kind, attempt)
			SELECT NEW.id, NEW.updated_at, OLD.current_step, 'step_completed', NEW.attempt_count
			WHERE OLD.status = 'running' AND NEW.status = 'running'
				AND NEW.current_step IN ('episode_notes','artifact_publish')
				AND OLD.current_step <> NEW.current_step AND OLD.current_step <> '';
			INSERT INTO processing_run_events(run_id, occurred_at, step, kind, attempt, error_code)
			SELECT NEW.id, NEW.updated_at,
				CASE WHEN NEW.next_attempt_at IS NOT NULL OR NEW.current_step = '' THEN OLD.current_step ELSE NEW.current_step END,
				CASE
					WHEN NEW.status IN ('completed','failed','cancelled') THEN NEW.status
					WHEN NEW.next_attempt_at IS NOT NULL THEN 'retry_scheduled'
					WHEN NEW.attempt_count > OLD.attempt_count THEN 'started'
					WHEN NEW.current_step = '' THEN 'step_completed'
					WHEN NEW.status = 'waiting_external' THEN 'waiting'
					ELSE 'started'
				END, NEW.attempt_count, NEW.error_code
			WHERE (NEW.status IN ('completed','failed','cancelled') AND NEW.status <> OLD.status)
				OR (NEW.next_attempt_at IS NOT NULL AND NEW.next_attempt_at IS NOT OLD.next_attempt_at)
				OR NEW.attempt_count > OLD.attempt_count
				OR (NEW.current_step <> OLD.current_step AND OLD.status <> 'waiting_external' AND NEW.status <> 'waiting_external')
				OR (NEW.status = 'waiting_external' AND OLD.status <> NEW.status AND NOT EXISTS (
					SELECT 1 FROM processing_run_events WHERE run_id = NEW.id AND step = NEW.current_step
					AND kind = 'waiting' AND attempt = NEW.attempt_count));
		 END`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}
