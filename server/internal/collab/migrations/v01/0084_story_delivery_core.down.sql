DROP TABLE collab.evidence;
DROP TABLE collab.work_link;
ALTER TABLE collab.story
    DROP COLUMN IF EXISTS dispatched_at,
    DROP COLUMN IF EXISTS dispatched_by,
    DROP COLUMN IF EXISTS dispatch_stage,
    DROP COLUMN IF EXISTS dispatch_assignee_id,
    DROP COLUMN IF EXISTS dispatch_assignee_type,
    DROP COLUMN IF EXISTS state_linkage_json,
    DROP COLUMN IF EXISTS custom_json,
    DROP COLUMN IF EXISTS criteria_json,
    DROP COLUMN IF EXISTS description;

ALTER TABLE collab.template
    DROP COLUMN IF EXISTS story_state_linkage_json;
