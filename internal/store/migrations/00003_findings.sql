-- +goose Up
CREATE TABLE findings (
    id INTEGER PRIMARY KEY,
    event_id INTEGER NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    time TEXT NOT NULL,
    rule_id TEXT NOT NULL,
    severity TEXT NOT NULL,
    preview TEXT NOT NULL
);
CREATE INDEX findings_time ON findings(time);
CREATE INDEX findings_rule ON findings(rule_id);

-- +goose Down
DROP TABLE findings;
