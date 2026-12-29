-- reeltinee: additive
-- Existing episodes get their age on the next indexing pass.
ALTER TABLE dialogue_items ADD COLUMN content_age INTEGER;

CREATE TRIGGER session_push_cleanup AFTER DELETE ON sessions BEGIN
    DELETE FROM push_devices WHERE session_id = OLD.id;
END;
