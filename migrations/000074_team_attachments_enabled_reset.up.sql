-- From 1.31.1 a team's settings.attachments_enabled takes part in the
-- attachment policy (assignment, then team, then domain, then org) and only
-- org.domains.manage may change it. Before, the value was stored but had no
-- effect, and team leads could set it. An "enabled" left behind by a team lead
-- would now override a domain or organization that turned attachments off, so
-- it is removed and the team inherits again. "disabled" is kept: it can only
-- narrow the policy.
UPDATE teams
SET settings = settings - 'attachments_enabled'
WHERE settings->>'attachments_enabled' = 'enabled';
