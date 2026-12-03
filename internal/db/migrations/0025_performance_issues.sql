-- Performance issues: problems found in transactions' spans (N+1 queries, slow queries, …) become issues
-- next to errors. A project can turn the detection off.
ALTER TABLE issues ADD COLUMN category text NOT NULL DEFAULT 'error' CHECK (category IN ('error', 'performance'));
ALTER TABLE projects ADD COLUMN detect_performance_issues boolean NOT NULL DEFAULT true;
