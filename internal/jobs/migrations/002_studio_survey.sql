CREATE TABLE IF NOT EXISTS studio_survey (
    id BIGSERIAL PRIMARY KEY,
    respondent_key TEXT NOT NULL UNIQUE,
    rating SMALLINT NOT NULL CHECK (rating BETWEEN 1 AND 5),
    device TEXT NOT NULL,
    os_name TEXT NOT NULL,
    main_use TEXT NOT NULL DEFAULT '',
    boards TEXT NOT NULL,
    board_model TEXT NOT NULL DEFAULT '',
    blocks TEXT NOT NULL,
    simulation TEXT NOT NULL,
    suggestion TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
