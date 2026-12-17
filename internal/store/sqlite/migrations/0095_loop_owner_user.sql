-- A loop's owner is a hub user (ADR-0075, #1935). owner_user_id names
-- them, and goes when they do. owner_tg_user_id and owner_slack_user_id
-- now hold only an unclaimed owner: the account that owned the loop
-- before, linked to no user, kept until 1.1 so owner_dm reaches the same
-- person. They are set only while owner_user_id is NULL.
ALTER TABLE loops ADD COLUMN owner_user_id TEXT REFERENCES users(id) ON DELETE SET NULL;

-- The captured private chat names the person it is with, so a chat
-- cached for one person is never used for another.
ALTER TABLE loops ADD COLUMN owner_dm_person TEXT NOT NULL DEFAULT '';
UPDATE loops SET owner_dm_person = 'tg:' || owner_tg_user_id
    WHERE slack_bot_token = '' AND owner_tg_user_id <> 0 AND owner_dm_chat_id <> 0;
UPDATE loops SET owner_dm_person = 'slack:' || owner_slack_user_id
    WHERE slack_bot_token <> '' AND owner_slack_user_id <> '' AND owner_slack_dm_channel <> '';

-- The owning account is the one on the loop's own surface, or the
-- Telegram one for a loop with no surface. Any other goes: a Slack loop's
-- leftover Telegram owner above all.
UPDATE loops SET owner_tg_user_id = 0, owner_dm_chat_id = 0 WHERE slack_bot_token <> '';
UPDATE loops SET owner_slack_user_id = '', owner_slack_dm_channel = '' WHERE slack_bot_token = '';

-- An owning account linked to a user makes that user the owner. One
-- linked to nobody stays, as the unclaimed owner.
UPDATE loops SET
    owner_user_id = (SELECT user_id FROM user_links WHERE person = 'tg:' || loops.owner_tg_user_id),
    owner_tg_user_id = 0
    WHERE owner_tg_user_id <> 0
      AND EXISTS (SELECT 1 FROM user_links WHERE person = 'tg:' || loops.owner_tg_user_id);
UPDATE loops SET
    owner_user_id = (SELECT user_id FROM user_links WHERE person = 'slack:' || loops.owner_slack_user_id),
    owner_slack_user_id = ''
    WHERE owner_slack_user_id <> ''
      AND EXISTS (SELECT 1 FROM user_links WHERE person = 'slack:' || loops.owner_slack_user_id);
