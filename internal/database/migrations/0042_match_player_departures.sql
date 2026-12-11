-- Players who left the venue early during an event. A row here marks the
-- player as gone for this event only: they stay in the pool and keep their
-- play history, but the draw (AI, prompt, manual paste, susulan, referee
-- assignment) skips them until the row is removed.
CREATE TABLE IF NOT EXISTS match_player_departures (
    event_id UUID NOT NULL REFERENCES match_events(id) ON DELETE CASCADE,
    player_id UUID NOT NULL REFERENCES players(id) ON DELETE CASCADE,
    left_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (event_id, player_id)
);
