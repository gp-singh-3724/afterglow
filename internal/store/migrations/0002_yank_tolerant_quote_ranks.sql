-- A yanked quote is a tombstone, not a quote.
--
-- recap_quotes keeps yanked rows forever: the removal has to be auditable and
-- the message must never be re-selected, which is why SaveRecap deletes only
-- the un-yanked rows on a regeneration. But UNIQUE (recap_id, slot, rank) did
-- not know that, so the tombstone went on holding its (slot, rank) pair and the
-- next regeneration collided with it -- permanently, because the collision is
-- deterministic and promoteAndRank always renumbers to the same dense ranks.
--
-- The natural trigger is a privacy one: ForgetAuthor yanks a viewer's quotes
-- across every recap including pending ones, and the operator's next action is
-- to regenerate.
--
-- Making the index partial lets a live quote take a rank a tombstone is holding,
-- while still refusing two LIVE quotes in one place, which is the invariant the
-- page actually depends on.

ALTER TABLE recap_quotes
    DROP CONSTRAINT recap_quotes_recap_id_slot_rank_key;

CREATE UNIQUE INDEX recap_quotes_live_slot_rank_idx
    ON recap_quotes (recap_id, slot, rank)
    WHERE yanked_at IS NULL;

-- Serves the yanked-message lookup the recap pipeline runs before it assembles
-- a prompt, so a message somebody removed is never offered to the model again.
CREATE INDEX recap_quotes_yanked_idx
    ON recap_quotes (recap_id) WHERE yanked_at IS NOT NULL;
