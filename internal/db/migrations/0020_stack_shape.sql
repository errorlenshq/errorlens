-- An issue's stack shape: a hash of its in-app frames without the error type or message, so issues raised
-- along the same code path can be shown as similar even when grouping kept them apart. Empty without a stack.
ALTER TABLE issues ADD COLUMN stack_shape text NOT NULL DEFAULT '';
CREATE INDEX issues_stack_shape_idx ON issues (project_id, stack_shape) WHERE stack_shape <> '';
