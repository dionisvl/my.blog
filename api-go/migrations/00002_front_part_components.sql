-- +goose Up
-- Explicit component opt-in. Existing rows get NULL and false: no legacy front part shows a component.
ALTER TABLE front_parts
    ADD COLUMN component_key VARCHAR(64) DEFAULT NULL,
    ADD COLUMN component_enabled BOOLEAN DEFAULT FALSE NOT NULL,
    ADD COLUMN component_position INTEGER DEFAULT 0 NOT NULL;

ALTER TABLE front_parts
    ADD CONSTRAINT chk_front_parts_component_key
        CHECK (component_key IS NULL OR component_key ~ '^[a-z][a-z0-9]*(\.[a-z][a-z0-9-]*)+$'),
    ADD CONSTRAINT chk_front_parts_component_position CHECK (component_position BETWEEN 0 AND 999),
    ADD CONSTRAINT chk_front_parts_component_enabled CHECK (NOT component_enabled OR component_key IS NOT NULL);

-- At most one enabled row per component.
CREATE UNIQUE INDEX uniq_front_parts_component_enabled ON front_parts (component_key) WHERE component_enabled;

-- +goose Down
DROP INDEX uniq_front_parts_component_enabled;

ALTER TABLE front_parts
    DROP CONSTRAINT chk_front_parts_component_enabled,
    DROP CONSTRAINT chk_front_parts_component_position,
    DROP CONSTRAINT chk_front_parts_component_key;

ALTER TABLE front_parts
    DROP COLUMN component_position,
    DROP COLUMN component_enabled,
    DROP COLUMN component_key;
