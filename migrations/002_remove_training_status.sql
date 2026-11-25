-- All saved trainings are completed; keep the rows, remove the obsolete status.
-- Apply after 001_profile_update.sql. Safe to repeat on an already updated schema.
BEGIN;
DO $$
BEGIN
 IF EXISTS (
  SELECT 1 FROM information_schema.columns
  WHERE table_schema = current_schema() AND table_name = 'trainings' AND column_name = 'status'
 ) THEN
  -- Previously excluded rows now contribute to statistics. Invalidate their AI cache.
  INSERT INTO profile_revisions (user_id, revision)
  SELECT DISTINCT user_id, 1 FROM trainings WHERE status <> 'completed'
  ON CONFLICT (user_id) DO UPDATE SET revision = profile_revisions.revision + 1;
  UPDATE coach_jobs SET is_stale = true
  WHERE kind = 'insight' AND user_id IN (SELECT user_id FROM trainings WHERE status <> 'completed');
  ALTER TABLE trainings DROP COLUMN status;
 END IF;
END $$;
COMMIT;
