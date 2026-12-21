-- Refresh-token rotation bookkeeping.
--
-- rotated_at / replaced_by record that a session was retired by a normal
-- refresh and which session succeeded it. A browser that opens two tabs at
-- once sends the same refresh cookie twice; the request that loses the race
-- used to be indistinguishable from a stolen token being replayed, so the
-- whole token family was revoked and the user was signed out everywhere.
-- With the successor on record, a repeat of the rotated token from the same
-- client within a short grace window is answered from that successor instead.
--
-- authenticated_at is when the user last proved who they are for this chain
-- (password, SSO sign-in or SSO re-authentication). Rotation carries it
-- forward unchanged, so it answers "how recently did this user sign in" for
-- actions that demand a recent sign-in, such as deleting an SSO-only account.
-- Existing rows are left NULL: their real sign-in time is unknown, and NULL is
-- treated as "not recent".
ALTER TABLE sessions
    ADD COLUMN IF NOT EXISTS rotated_at       TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS replaced_by      UUID,
    ADD COLUMN IF NOT EXISTS authenticated_at TIMESTAMPTZ;
