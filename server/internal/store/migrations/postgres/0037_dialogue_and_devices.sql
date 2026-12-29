-- reeltinee: additive
-- Existing episodes get their age on the next indexing pass.
ALTER TABLE dialogue_items ADD COLUMN content_age INTEGER;

CREATE FUNCTION session_push_cleanup() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM push_devices WHERE session_id = OLD.id;
    RETURN OLD;
END;
$$;
CREATE TRIGGER session_push_cleanup AFTER DELETE ON sessions
    FOR EACH ROW EXECUTE FUNCTION session_push_cleanup();
