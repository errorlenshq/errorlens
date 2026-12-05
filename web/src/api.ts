// Thin client for ErrorLens's JSON API. Cookies carry the session.

export type User = { id: string; email: string; name: string; isSuperuser: boolean; emailVerified: boolean };
export type Organization = { id: string; name: string; slug: string; role: string };
export type Project = {
  id: string;
  name: string;
  slug: string;
  platform: string;
  dsn: string;
  createdAt: string;
};

export type IssueStatus = "unresolved" | "resolved" | "ignored";
export type Priority = "high" | "medium" | "low";
export type PersonRef = { id: string; name: string; email: string };
export type ArchiveState = { until: string | null; untilTimesSeen: number | null; untilEscalating: boolean };
export type ArchiveRequest = { forMinutes?: number; untilCount?: number; untilEscalating?: boolean };
export type IssueChange = { status?: IssueStatus; assignee?: string; priority?: Priority; archive?: ArchiveRequest; inNextRelease?: boolean };
export type ActivityEntry = { id: number; kind: string; user: PersonRef | null; data: Record<string, unknown>; createdAt: string; editedAt: string | null };
export type Issue = {
  id: number;
  project: string;
  title: string;
  culprit: string;
  level: string;
  platform: string;
  category: "error" | "performance";
  status: IssueStatus;
  firstSeen: string;
  lastSeen: string;
  count: number;
  userCount: number;
  firstRelease: string;
  lastRelease: string;
  regressedAt: string | null;
  trend: number[];
  priority: Priority;
  assignee: PersonRef | null;
  resolvedInRelease: string | null;
  archive: ArchiveState | null;
};
export type FeedbackItem = {
  id: string; project: string; name: string; email: string; message: string; url: string; environment: string; release: string;
  source: "widget" | "crash-report" | "api"; status: "new" | "resolved" | "spam"; receivedAt: string;
  eventId: string | null; issueId: number | null; issueTitle: string | null;
};
export type ProjectRules = { ownership: string; grouping: string };
export type SimilarIssue = { id: number; title: string; culprit: string; status: string; count: number; lastSeen: string; reasons: ("stack" | "location" | "type")[] };
export type MergedIssue = { id: number; title: string; culprit: string; count: number; lastSeen: string };
export type SavedSearch = { id: string; name: string; query: string; sort: string; shared: boolean; mine: boolean; createdAt: string };
export type TagSummary = { key: string; total: number; values: { value: string; count: number }[] };

export type EventSummary = {
  id: string;
  timestamp: string;
  receivedAt: string;
  level: string;
  title: string;
  release: string;
  environment: string;
  tags: Record<string, string>;
  scrubbed: number;
};
// Raw SDK event payload; shape varies by platform, so access defensively.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export type Payload = Record<string, any>;
export type Attachment = { id: string; name: string; contentType: string; kind: string; size: number };
export type EventDetail = EventSummary & { payload: Payload; prev: string | null; next: string | null; attachments: Attachment[] };


export type RateLimit = { count: number; window: number };
export type ProjectKey = { id: string; label: string; dsn: string; active: boolean; createdAt: string; rateLimit: RateLimit | null };
export type InboundFilters = { browserExtensions: boolean; localhost: boolean; webCrawlers: boolean; errorMessages: string[]; releases: string[] };
export type ProjectSettings = {
  id: string; name: string; slug: string; platform: string; retentionDays: number;
  scrubDefaults: boolean; scrubIp: "keep" | "truncate" | "drop"; sensitiveFields: string[]; safeFields: string[];
  filters: InboundFilters;
  keys: ProjectKey[];
  storeAttachments: boolean;
  storeReplays: boolean;
  detectPerformanceIssues: boolean;
};
export type AlertChannel = { id: string; kind: string; name: string; target: string; hasSecret: boolean; enabled: boolean; createdAt: string };
export type AlertRule = {
  id: string; name: string; project: string | null; trigger: "new_issue" | "regression" | "frequency";
  threshold: number; windowMinutes: number; minLevel: string; environment: string; channelIds: string[];
  cooldownMinutes: number; enabled: boolean;
};
export type AlertHistory = { id: number; rule: string | null; issueId: number | null; issueTitle: string | null; channel: string | null; status: string; error: string; createdAt: string };
export type Member = { userId: string; email: string; name: string; role: string; joinedAt: string };
export type Invitation = { email: string; role: string; createdAt: string; expiresAt: string };
export type AuditEntry = { id: number; actorEmail: string | null; action: string; target: string; ip: string; createdAt: string };

export type LogLine = { id: number; timestamp: string; project: string; severity: string; body: string; traceId: string; release: string; environment: string; attributes: Record<string, string> };
export type Release = {
  version: string; project: string; firstEvent: string | null; lastEvent: string | null; createdAt: string; newIssues: number; files: number;
  sessions: number; crashFreeSessions: number | null; crashFreeUsers: number | null; adoption: number | null;
  commits: number; deployEnv: string | null; deployedAt: string | null;
};
export type Commit = { sha: string; repository: string; message: string; authorName: string; authorEmail: string; timestamp: string | null; files: string[]; url: string };
export type SuspectCommit = Commit & { release: string; reason: string };
export type SourceLink = { repository: string; stackRoot: string; sourceRoot: string; baseUrl: string; lineAnchor: string };
export type Deploy = { id: number; release: string; environment: string; name: string; url: string; startedAt: string | null; finishedAt: string };
export type Repository = { id: string; name: string; url: string; provider: string };
export type CodeMapping = { id: string; project: string; repositoryId: string; repository: string; stackRoot: string; sourceRoot: string; branch: string };
export type StatsData = {
  period: string; bucket: "hour" | "day";
  series: { key: string; outcome: string; count: number }[];
  categories: { key: string; outcome: string; count: number }[];
  projects: { key: string; outcome: string; count: number }[];
};
export type ExploreQuery = { dataset: string; aggregate: string; groupBy: string; filters: { field: string; op: "=" | "!=" | "~"; value: string }[]; period: string; limit?: number };
export type ExploreResult = { interval: "hour" | "day"; series: { t: string; group: string; value: number }[]; table: { group: string; value: number }[]; total: number };
export type Widget = {
  title: string; display: "line" | "bar" | "table" | "number"; source: "explore" | "metric"; width: number;
  query?: ExploreQuery; metric?: { name: string; agg?: string; groupBy?: string; project?: string; period?: string };
};
export type Dashboard = { id: string; title: string; widgets: Widget[]; updatedAt: string };
export type MetricAlert = {
  id: string; name: string; source: "explore" | "metric" | "crash_free"; query: Record<string, unknown>;
  comparison: "above" | "below"; warning: number | null; critical: number; windowMinutes: number; channelIds: string[]; enabled: boolean;
  state: "ok" | "warning" | "critical"; lastValue: number | null; lastChecked: string | null; changedAt: string | null;
};
export type Integration = { id: string; kind: string; name: string; config: { repo?: string; baseUrl?: string; projectKey?: string; issueType?: string; teamId?: string } };
export type IssueLink = { kind: string; externalId: string; url: string; title: string; createdAt: string };
export type NotificationSettings = { assigned: boolean; comments: boolean; regressions: boolean };
export type Forwarder = {
  id: string; kind: "webhook" | "splunk" | "s3"; enabled: boolean; hasSecret: boolean; lastSentAt: string | null; lastError: string;
  config: { url?: string; index?: string; bucket?: string; region?: string; prefix?: string; endpoint?: string; accessKeyId?: string };
};
export type Team = { id: string; slug: string; name: string; members: { id: string; email: string; name: string }[]; projects: string[] };
export type SLO = {
  id: string; project: string; name: string; kind: "availability" | "latency"; target: number; windowDays: number; thresholdMs: number; transaction: string;
  total: number; good: number; sli: number | null; budgetRemaining: number | null; burnRate1h: number | null; burnRate24h: number | null;
};
export type StatusPage = { id: string; slug: string; title: string; monitorIds: string[]; published: boolean; url: string };
export type HealthPeriod = "24h" | "7d" | "14d" | "30d" | "90d";
export type ReleaseHealth = {
  release: string; project: string; period: HealthPeriod; newIssues: number;
  firstEvent: string | null; lastEvent: string | null; createdAt: string;
  totals: {
    sessions: number; errored: number; crashed: number; abnormal: number; users: number; crashedUsers: number;
    crashFreeSessions: number | null; crashFreeUsers: number | null; adoption: number | null;
  };
  series: { t: string; sessions: number; errored: number; crashed: number }[];
  environments: { environment: string; sessions: number; crashed: number; crashFreeSessions: number | null }[];
};
export type APIToken = {
  id: string; name: string; prefix: string; role: string; createdAt: string; lastUsedAt: string | null;
  scopes: string[] | null; expiresAt: string | null;
};

export type AuthConfig = { tenantDomain?: string; publicUrl?: string; signupEnabled: boolean; emailEnabled: boolean; sso: { name: string; url: string } | null };
export type BillingInfo = {
  plan: string; quota: number | null; used: number; dropped: number; status: string; hasCustomer: boolean;
  billingEnabled: boolean; plans?: { id: string; label: string; quota: number }[];
  days: { day: string; accepted: number; dropped: number; logs: number }[];
};
export type Session = { id: string; createdAt: string; lastSeenAt: string; ip: string; userAgent: string; current: boolean };

export type AdminPlan = { id: string; label: string; quota: number | null; note: string; custom: boolean; orgs: number };
export type AdminOrg = {
  id: string; name: string; slug: string; plan: string; quota: number | null; billingStatus: string; members: number; projects: number;
  usedThisMonth: number; createdAt: string; suspendedAt: string | null; suspendedReason: string; deletedAt: string | null;
};
export type AdminDay = { day: string; accepted: number; dropped: number };
export type AdminOverview = {
  counts: Record<string, number>;
  days: AdminDay[];
  database: { bytes: number; tables: { name: string; bytes: number }[] };
  server: {
    version: string; commit: string; publicUrl: string; hosted: boolean; signupEnabled: boolean; tenantDomain: string;
    email: boolean; emailProvider: string; billing: boolean; sso: string;
  };
};
export type AdminUser = {
  id: string; email: string; name: string; isSuperuser: boolean; emailVerified: boolean; mfaEnabled: boolean; sso: boolean;
  disabledAt: string | null; organizations: number; lastSeen: string | null; createdAt: string;
};
export type AdminUserDetail = {
  user: AdminUser;
  organizations: { orgId: string; name: string; slug: string; role: string; joinedAt: string }[];
  sessions: { createdAt: string; lastSeen: string; ip: string; userAgent: string }[];
};
export type AdminOrgDetail = {
  organization: AdminOrg;
  members: { userId: string; email: string; name: string; role: string; disabled: boolean }[];
  projects: { id: string; name: string; slug: string; platform: string; createdAt: string }[];
  days: AdminDay[];
};
export type AdminJobs = {
  kinds: { kind: string; pending: number; running: number; failed: number; oldestPending: string | null }[];
  failed: { id: number; kind: string; attempts: number; lastError: string; runAt: string; createdAt: string }[];
};
export type AdminAuditEntry = {
  id: number; action: string; target: string; ip: string; actor: string | null; organization: string | null; orgId: string | null;
  data: Record<string, unknown>; createdAt: string;
};
export type PlanInput = { id?: string; label: string; quota: number | null; note: string };

export type TxSummary = { name: string; project: string; op: string; count: number; p50: number; p95: number; avg: number; failureRate: number; perMinute: number };
export type TxRow = { id: string; traceId: string; name: string; project: string; op: string; status: string; start: string; durationMs: number; release: string; environment: string; tags: Record<string, string> };
export type Span = { spanId: string; parentId?: string; op: string; description: string; status?: string; startMs: number; durationMs: number; data?: Record<string, string> };
export type VitalKey = "lcp" | "inp" | "cls" | "fcp" | "ttfb";
export type VitalMeta = { key: VitalKey; name: string; unit: "ms" | ""; good: number; poor: number; weight: number };
export type VitalStat = { p75: number; count: number; good: number; meh: number; poor: number };
export type VitalsSummary = { vitals: Partial<Record<VitalKey, VitalStat>>; score: number | null; pageloads: number };
export type WebVitals = {
  vitals: VitalMeta[]; overall: VitalsSummary; environments: string[];
  series: { day: string; p75: Partial<Record<VitalKey, number>>; score: number | null }[];
  pages: (VitalsSummary & { project: string; page: string })[];
};
export type PageLoad = { id: string; traceId: string; start: string; durationMs: number; release: string; measurements: Partial<Record<VitalKey, number>>; tags: Record<string, string> };
export type TraceView = {
  traceId: string; transactions: (TxRow & { spans: Span[]; measurements?: Partial<Record<VitalKey, number>>; profileId?: string })[];
  errors: { issueId: number; eventId: string; title: string; level: string; timestamp: string }[]; logs: LogLine[];
};
export type Monitor = {
  id: string; project: string; slug: string; name: string; kind: "cron" | "uptime"; schedule: string; timezone: string;
  checkinMarginMinutes: number; maxRuntimeMinutes: number; url: string; intervalSeconds: number; timeoutSeconds: number;
  expectedStatus: number; status: string; lastCheckIn: string | null; nextExpected: string | null; channelIds: string[]; enabled: boolean; recent: string[];
};
export type CheckIn = { id: string; status: string; startedAt: string; finishedAt: string | null; durationMs: number | null; environment: string; details: string };

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message);
  }
}

// Identical GETs already in flight share one network request.
const inflight = new Map<string, Promise<unknown>>();

function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  if (method !== "GET") return send<T>(method, path, body);
  const hit = inflight.get(path);
  if (hit) return hit as Promise<T>;
  const p = send<T>(method, path).finally(() => inflight.delete(path));
  inflight.set(path, p);
  return p;
}

// Project lists change rarely but almost every page needs one: keep them
// for a short while, and forget them whenever projects change.
const projectCache = new Map<string, { at: number; data: Promise<Project[]> }>();
const PROJECT_TTL = 60_000;
function cachedProjects(org: string): Promise<Project[]> {
  const c = projectCache.get(org);
  if (c && Date.now() - c.at < PROJECT_TTL) return c.data;
  const data = request<Project[]>("GET", `/organizations/${org}/projects`);
  data.catch(() => projectCache.delete(org));
  projectCache.set(org, { at: Date.now(), data });
  return data;
}
function forgetProjects<T>(org: string, p: Promise<T>): Promise<T> {
  projectCache.delete(org);
  return p.finally(() => projectCache.delete(org));
}

async function send<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(`/api/0${path}`, {
    method,
    credentials: "same-origin",
    headers: body !== undefined ? { "Content-Type": "application/json" } : undefined,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  if (res.status === 204) return undefined as T;
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new ApiError(res.status, data.error ?? `Request failed (${res.status})`);
  return data as T;
}

const qs = (params: Record<string, string | number | undefined>) => {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== "") p.set(k, String(v));
  const s = p.toString();
  return s ? `?${s}` : "";
};

export const api = {
  setupStatus: () => request<{ needsSetup: boolean }>("GET", "/setup/status"),
  setup: (b: { name: string; email: string; password: string; organizationName: string }) =>
    request<{ user: User; organization: Organization }>("POST", "/setup", b),
  login: (email: string, password: string) =>
    request<{ mfaRequired: true; mfaToken: string } | undefined>("POST", "/auth/login", { email, password }),
  loginMFA: (mfaToken: string, code: string) => request<void>("POST", "/auth/login/mfa", { mfaToken, code }),
  authConfig: () => request<AuthConfig>("GET", "/auth/config"),
  signup: (b: { name: string; email: string; password: string; organizationName: string }) =>
    request<{ organization: Organization; emailVerified: boolean }>("POST", "/auth/signup", b),
  verifyEmail: (token: string) => request<{ verified: boolean }>("POST", "/auth/verify-email", { token }),
  resendVerification: () => request<void>("POST", "/auth/verify-email/resend", {}),
  forgotPassword: (email: string) => request<void>("POST", "/auth/password/forgot", { email }),
  resetPassword: (token: string, password: string) => request<void>("POST", "/auth/password/reset", { token, password }),
  changePassword: (currentPassword: string, newPassword: string) => request<void>("POST", "/auth/password", { currentPassword, newPassword }),
  mfaStatus: () => request<{ enabled: boolean; recoveryCodesLeft: number }>("GET", "/auth/mfa"),
  sessions: () => request<Session[]>("GET", "/auth/sessions"),
  orgSecurity: (org: string) => request<{ require2fa: boolean; spikeProtection: boolean; hasQuota: boolean; teamProjectAccess: boolean; scim: boolean }>("GET", `/organizations/${org}/security`),
  updateOrgSecurity: (org: string, change: { require2fa?: boolean; spikeProtection?: boolean; teamProjectAccess?: boolean }) =>
    request<{ require2fa: boolean; spikeProtection: boolean; teamProjectAccess: boolean }>("PUT", `/organizations/${org}/security`, change),
  revokeSession: (id: string) => request<void>("DELETE", `/auth/sessions/${id}`),
  revokeOtherSessions: () => request<void>("DELETE", "/auth/sessions"),
  mfaSetup: () => request<{ secret: string; uri: string }>("POST", "/auth/mfa/setup", {}),
  mfaConfirm: (code: string) => request<{ enabled: boolean; recoveryCodes: string[] }>("POST", "/auth/mfa/confirm", { code }),
  mfaDisable: (password: string) => request<void>("POST", "/auth/mfa/disable", { password }),
  createOrganization: (name: string) => request<Organization>("POST", "/organizations", { name }),
  billing: (org: string) => request<BillingInfo>("GET", `/organizations/${org}/billing`),
  billingCheckout: (org: string, plan: string) => request<{ url: string }>("POST", `/organizations/${org}/billing/checkout`, { plan }),
  billingPortal: (org: string) => request<{ url: string }>("POST", `/organizations/${org}/billing/portal`, {}),
  performance: (org: string, p: { period?: string; project?: string; query?: string; sort?: string }) =>
    request<TxSummary[]>("GET", `/organizations/${org}/performance${qs(p)}`),
  transactions: (org: string, p: { name: string; period?: string; project?: string; sort?: string; offset?: number }) =>
    request<TxRow[]>("GET", `/organizations/${org}/transactions${qs(p)}`),
  trace: (org: string, id: string) => request<TraceView>("GET", `/organizations/${org}/traces/${id}`),
  webVitals: (org: string, p: { period?: string; project?: string; environment?: string; page?: string }) =>
    request<WebVitals>("GET", `/organizations/${org}/web-vitals${qs(p)}`),
  pageLoads: (org: string, p: { project: string; page: string; period?: string; environment?: string; sort?: string; offset?: number }) =>
    request<PageLoad[]>("GET", `/organizations/${org}/web-vitals/pageloads${qs(p)}`),
  insights: (org: string, module: InsightModule, p: { period?: string; project?: string; system?: string; group?: string; sort?: string }) =>
    request<Insights>("GET", `/organizations/${org}/insights/${module}${qs(p)}`),
  metrics: (org: string, project?: string) => request<MetricName[]>("GET", `/organizations/${org}/metrics${qs({ project })}`),
  metricQuery: (org: string, p: { name: string; agg?: string; groupBy?: string; filter?: string; project?: string; period?: string }) =>
    request<MetricResult>("GET", `/organizations/${org}/metrics/query${qs(p)}`),
  replays: (org: string, p: { project?: string; query?: string; errors?: string; period?: string; offset?: number }) =>
    request<Replay[]>("GET", `/organizations/${org}/replays${qs(p)}`),
  replay: (org: string, id: string) => request<Replay>("GET", `/organizations/${org}/replays/${id}`),
  replayErrors: (org: string, id: string) =>
    request<{ eventId: string; issueId: number; title: string; level: string; timestamp: string }[]>("GET", `/organizations/${org}/replays/${id}/errors`),
  replayRecording: (org: string, id: string) => request<unknown[]>("GET", `/organizations/${org}/replays/${id}/recording`),
  profiles: (org: string, p: { transaction?: string; project?: string; period?: string }) =>
    request<ProfileRow[]>("GET", `/organizations/${org}/profiles${qs(p)}`),
  profile: (org: string, id: string) => request<{ profile: ProfileRow; tree: FlameNode }>("GET", `/organizations/${org}/profiles/${id}`),
  profileFunctions: (org: string, p: { transaction?: string; project?: string; period?: string; inApp?: string }) =>
    request<ProfileFunction[]>("GET", `/organizations/${org}/profiles/functions${qs(p)}`),
  monitors: (org: string) => request<Monitor[]>("GET", `/organizations/${org}/monitors`),
  monitor: (org: string, id: string, before?: string) =>
    request<{ monitor: Monitor; checkins: CheckIn[] }>("GET", `/organizations/${org}/monitors/${id}${qs({ before })}`),
  saveMonitor: (org: string, b: Partial<Monitor>, id?: string) =>
    request<{ id: string }>(id ? "PUT" : "POST", `/organizations/${org}/monitors${id ? `/${id}` : ""}`, b),
  deleteMonitor: (org: string, id: string) => request<void>("DELETE", `/organizations/${org}/monitors/${id}`),
  adminOverview: () => request<AdminOverview>("GET", "/admin/overview"),
  adminOrgs: (q = "") => request<AdminOrg[]>("GET", `/admin/organizations${qs({ q })}`),
  adminOrg: (id: string) => request<AdminOrgDetail>("GET", `/admin/organizations/${id}`),
  adminSuspendOrg: (id: string, suspended: boolean, reason = "") =>
    request<void>("POST", `/admin/organizations/${id}/suspend`, { suspended, reason }),
  adminDeleteOrg: (id: string, confirm: string, password: string) =>
    request<void>("POST", `/admin/organizations/${id}/delete`, { confirm, password }),
  adminUsers: (q = "", filter = "") => request<AdminUser[]>("GET", `/admin/users${qs({ q, filter })}`),
  adminUser: (id: string) => request<AdminUserDetail>("GET", `/admin/users/${id}`),
  adminUpdateUser: (id: string, b: { disabled?: boolean; isSuperuser?: boolean; emailVerified?: boolean; password?: string }) =>
    request<void>("PUT", `/admin/users/${id}`, b),
  adminLogoutUser: (id: string) => request<void>("POST", `/admin/users/${id}/logout`, {}),
  adminResetUser2FA: (id: string) => request<void>("POST", `/admin/users/${id}/reset-2fa`, {}),
  adminDeleteUser: (id: string, password: string) => request<void>("POST", `/admin/users/${id}/delete`, { password }),
  adminCreatePlan: (p: PlanInput) => request<{ id: string }>("POST", "/admin/plans", p),
  adminUpdatePlan: (id: string, p: PlanInput) => request<void>("PUT", `/admin/plans/${id}`, p),
  adminDeletePlan: (id: string) => request<void>("DELETE", `/admin/plans/${id}`),
  adminJobs: () => request<AdminJobs>("GET", "/admin/jobs"),
  adminRetryJobs: (id = 0) => request<{ count: number }>("POST", "/admin/jobs/retry", { id }),
  adminDiscardJobs: (id = 0) => request<{ count: number }>("POST", "/admin/jobs/discard", { id }),
  adminAudit: (q = "", action = "", before = 0) =>
    request<AdminAuditEntry[]>("GET", `/admin/audit-log${qs({ q, action, before: before || undefined })}`),
  adminUpdateOrg: (id: string, plan: string) => request<{ ok: boolean }>("PUT", `/admin/organizations/${id}`, { plan }),
  adminPlans: () => request<{ hosted: boolean; plans: AdminPlan[] }>("GET", "/admin/plans"),
  adminEmail: () => request<{ enabled: boolean; provider: string; from: string }>("GET", "/admin/email"),
  adminEmailTest: (to: string) => request<{ sent: boolean; to: string }>("POST", "/admin/email/test", { to }),
  logout: () => request<void>("POST", "/auth/logout", {}),
  closeAccount: (password: string) => request<void>("POST", "/auth/account/close", { password }),
  deleteOrg: (org: string, confirm: string, password: string) => request<void>("POST", `/organizations/${org}/delete`, { confirm, password }),
  me: () => request<{ user: User; organizations: Organization[] }>("GET", "/auth/me"),
  projects: (org: string) => cachedProjects(org),
  createProject: (org: string, name: string, platform: string) =>
    forgetProjects(org, request<Project>("POST", `/organizations/${org}/projects`, { name, platform })),

  issues: (org: string, p: { status?: string; project?: string; environment?: string; query?: string; sort?: string; offset?: number }) =>
    request<{ issues: Issue[]; total: number; totalCapped?: boolean }>("GET", `/organizations/${org}/issues${qs(p)}`),
  issue: (org: string, id: number) =>
    request<{ issue: Issue; tags: TagSummary[] }>("GET", `/organizations/${org}/issues/${id}`),
  setIssueStatus: (org: string, id: number, status: IssueStatus) =>
    request<Issue>("PUT", `/organizations/${org}/issues/${id}`, { status }),
  updateIssue: (org: string, id: number, change: IssueChange) => request<Issue>("PUT", `/organizations/${org}/issues/${id}`, change),
  bulkUpdateIssues: (org: string, ids: number[], change: IssueChange) =>
    request<{ updated: number }>("PUT", `/organizations/${org}/issues`, { ids, ...change }),
  mergeIssues: (org: string, ids: number[]) => request<{ id: number; merged: number }>("POST", `/organizations/${org}/issues/merge`, { ids }),
  similarIssues: (org: string, id: number) => request<SimilarIssue[]>("GET", `/organizations/${org}/issues/${id}/similar`),
  mergedIssues: (org: string, id: number) => request<MergedIssue[]>("GET", `/organizations/${org}/issues/${id}/merged`),
  unmergeIssue: (org: string, id: number, issue: number) =>
    request<{ id: number; events: number }>("POST", `/organizations/${org}/issues/${id}/unmerge`, { issue }),
  feedback: (org: string, p: { status?: string; project?: string; query?: string; offset?: number }) =>
    request<{ feedback: FeedbackItem[]; total: number }>("GET", `/organizations/${org}/feedback${qs(p)}`),
  issueFeedback: (org: string, id: number) => request<FeedbackItem[]>("GET", `/organizations/${org}/issues/${id}/feedback`),
  setFeedbackStatus: (org: string, id: string, status: FeedbackItem["status"]) => request<void>("PUT", `/organizations/${org}/feedback/${id}`, { status }),
  deleteFeedback: (org: string, id: string) => request<void>("DELETE", `/organizations/${org}/feedback/${id}`),
  environments: (org: string) => request<string[]>("GET", `/organizations/${org}/environments`),
  savedSearches: (org: string) => request<SavedSearch[]>("GET", `/organizations/${org}/saved-searches`),
  saveSearch: (org: string, s: { name: string; query: string; sort: string; shared: boolean }) =>
    request<SavedSearch>("POST", `/organizations/${org}/saved-searches`, s),
  deleteSavedSearch: (org: string, id: string) => request<void>("DELETE", `/organizations/${org}/saved-searches/${id}`),
  issueActivity: (org: string, id: number) => request<ActivityEntry[]>("GET", `/organizations/${org}/issues/${id}/activity`),
  addComment: (org: string, id: number, text: string) => request<{ id: number }>("POST", `/organizations/${org}/issues/${id}/comments`, { text }),
  editComment: (org: string, id: number, cid: number, text: string) =>
    request<void>("PUT", `/organizations/${org}/issues/${id}/comments/${cid}`, { text }),
  deleteComment: (org: string, id: number, cid: number) => request<void>("DELETE", `/organizations/${org}/issues/${id}/comments/${cid}`),
  issueEvents: (org: string, id: number, before?: string) =>
    request<EventSummary[]>("GET", `/organizations/${org}/issues/${id}/events${qs({ before })}`),
  event: (org: string, issueId: number, eventId: string) =>
    request<EventDetail>("GET", `/organizations/${org}/issues/${issueId}/events/${eventId}`),

  projectRules: (org: string, p: string) => request<ProjectRules>("GET", `/organizations/${org}/projects/${p}/rules`),
  saveProjectRules: (org: string, p: string, r: ProjectRules) => request<ProjectRules>("PUT", `/organizations/${org}/projects/${p}/rules`, r),
  projectSettings: (org: string, p: string) => request<ProjectSettings>("GET", `/organizations/${org}/projects/${p}/`),
  saveProjectSettings: (org: string, p: string, b: Omit<ProjectSettings, "id" | "slug" | "keys">) =>
    forgetProjects(org, request<{ ok: boolean }>("PUT", `/organizations/${org}/projects/${p}/`, b)),
  attachmentURL: (org: string, id: string) => `/api/0/organizations/${org}/attachments/${id}`,
  attachmentText: async (org: string, id: string) => {
    const r = await fetch(`/api/0/organizations/${org}/attachments/${id}`, { credentials: "same-origin" });
    if (!r.ok) throw new Error(`download failed (${r.status})`);
    return r.text();
  },
  deleteProject: (org: string, p: string) => forgetProjects(org, request<void>("DELETE", `/organizations/${org}/projects/${p}/`)),
  createKey: (org: string, p: string, label: string) =>
    forgetProjects(org, request<{ ok: boolean }>("POST", `/organizations/${org}/projects/${p}/keys`, { label })),
  setKeyActive: (org: string, p: string, id: string, active: boolean) =>
    forgetProjects(org, request<{ ok: boolean }>("PUT", `/organizations/${org}/projects/${p}/keys/${id}`, { active })),
  setKeyRateLimit: (org: string, p: string, id: string, rateLimit: RateLimit | null) =>
    request<{ ok: boolean }>("PUT", `/organizations/${org}/projects/${p}/keys/${id}`, { rateLimit }),

  metricAlerts: (org: string) => request<MetricAlert[]>("GET", `/organizations/${org}/alerts/metric`),
  saveMetricAlert: (org: string, b: Omit<MetricAlert, "id" | "state" | "lastValue" | "lastChecked" | "changedAt">, id?: string) =>
    request<MetricAlert>(id ? "PUT" : "POST", `/organizations/${org}/alerts/metric${id ? `/${id}` : ""}`, b),
  deleteMetricAlert: (org: string, id: string) => request<void>("DELETE", `/organizations/${org}/alerts/metric/${id}`),
  integrations: (org: string) => request<Integration[]>("GET", `/organizations/${org}/integrations`),
  createIntegration: (org: string, b: { kind: string; name: string; token: string; config: Record<string, string> }) =>
    request<Integration>("POST", `/organizations/${org}/integrations`, b),
  deleteIntegration: (org: string, id: string) => request<void>("DELETE", `/organizations/${org}/integrations/${id}`),
  issueLinks: (org: string, id: number) => request<IssueLink[]>("GET", `/organizations/${org}/issues/${id}/links`),
  createIssueLink: (org: string, id: number, b: { integrationId?: string; url?: string; title?: string }) =>
    request<IssueLink>("POST", `/organizations/${org}/issues/${id}/links`, b),
  notificationSettings: (org: string) => request<NotificationSettings>("GET", `/organizations/${org}/notifications`),
  saveNotificationSettings: (org: string, b: NotificationSettings) => request<NotificationSettings>("PUT", `/organizations/${org}/notifications`, b),
  rotateScimToken: (org: string) => request<{ token: string; url: string }>("POST", `/organizations/${org}/scim/token`, {}),
  disableScim: (org: string) => request<void>("DELETE", `/organizations/${org}/scim/token`),
  slos: (org: string) => request<SLO[]>("GET", `/organizations/${org}/slos`),
  saveSLO: (org: string, id: string | null, b: Partial<SLO>) => request<{ id: string }>(id ? "PUT" : "POST", `/organizations/${org}/slos${id ? "/" + id : ""}`, b),
  deleteSLO: (org: string, id: string) => request<void>("DELETE", `/organizations/${org}/slos/${id}`),
  statusPages: (org: string) => request<StatusPage[]>("GET", `/organizations/${org}/status-pages`),
  saveStatusPage: (org: string, id: string | null, b: Omit<StatusPage, "id" | "url">) =>
    request<{ id: string }>(id ? "PUT" : "POST", `/organizations/${org}/status-pages${id ? "/" + id : ""}`, b),
  deleteStatusPage: (org: string, id: string) => request<void>("DELETE", `/organizations/${org}/status-pages/${id}`),
  aiSettings: (org: string) => request<{ enabled: boolean; baseUrl: string; model: string; hasKey: boolean }>("GET", `/organizations/${org}/ai`),
  saveAISettings: (org: string, b: { enabled: boolean; baseUrl: string; model: string; apiKey?: string; clearKey?: boolean }) =>
    request<void>("PUT", `/organizations/${org}/ai`, b),
  suggestFix: (org: string, issueId: number) => request<{ suggestion: string; model: string }>("POST", `/organizations/${org}/issues/${issueId}/suggest-fix`, {}),
  teams: (org: string) => request<Team[]>("GET", `/organizations/${org}/teams`),
  saveTeam: (org: string, id: string | null, b: { name: string; members: string[]; projects: string[] }) =>
    request<{ id: string }>(id ? "PUT" : "POST", `/organizations/${org}/teams${id ? "/" + id : ""}`, b),
  deleteTeam: (org: string, id: string) => request<void>("DELETE", `/organizations/${org}/teams/${id}`),
  forwarders: (org: string, p: string) => request<Forwarder[]>("GET", `/organizations/${org}/projects/${p}/forwarders`),
  createForwarder: (org: string, p: string, b: { kind: string; config: Forwarder["config"]; secret: string }) =>
    request<Forwarder>("POST", `/organizations/${org}/projects/${p}/forwarders`, b),
  deleteForwarder: (org: string, p: string, id: string) => request<void>("DELETE", `/organizations/${org}/projects/${p}/forwarders/${id}`),
  testForwarder: (org: string, p: string, id: string) => request<void>("POST", `/organizations/${org}/projects/${p}/forwarders/${id}/test`),
  channels: (org: string) => request<AlertChannel[]>("GET", `/organizations/${org}/alerts/channels`),
  createChannel: (org: string, b: { kind: string; name: string; url?: string; secret?: string; emails?: string[]; chatId?: string; region?: string }) =>
    request<{ id: string }>("POST", `/organizations/${org}/alerts/channels`, b),
  deleteChannel: (org: string, id: string) => request<void>("DELETE", `/organizations/${org}/alerts/channels/${id}`),
  testChannel: (org: string, id: string) => request<{ ok: boolean }>("POST", `/organizations/${org}/alerts/channels/${id}/test`, {}),
  rules: (org: string) => request<AlertRule[]>("GET", `/organizations/${org}/alerts/rules`),
  saveRule: (org: string, b: Partial<AlertRule> & { project?: string }, id?: string) =>
    request<{ id: string }>(id ? "PUT" : "POST", `/organizations/${org}/alerts/rules${id ? `/${id}` : ""}`, b),
  deleteRule: (org: string, id: string) => request<void>("DELETE", `/organizations/${org}/alerts/rules/${id}`),
  alertHistory: (org: string, before?: number) => request<AlertHistory[]>("GET", `/organizations/${org}/alerts/history${qs({ before })}`),

  members: (org: string) => request<{ members: Member[]; invitations: Invitation[] }>("GET", `/organizations/${org}/members`),
  invite: (org: string, email: string, role: string) =>
    request<{ added?: boolean; invited?: boolean; emailed?: boolean; link?: string }>("POST", `/organizations/${org}/members`, { email, role }),
  revokeInvite: (org: string, email: string) => request<void>("DELETE", `/organizations/${org}/invitations/${encodeURIComponent(email)}`),
  setMemberRole: (org: string, userId: string, role: string) => request<void>("PUT", `/organizations/${org}/members/${userId}`, { role }),
  removeMember: (org: string, userId: string) => request<void>("DELETE", `/organizations/${org}/members/${userId}`),
  auditLog: (org: string, before?: number) => request<AuditEntry[]>("GET", `/organizations/${org}/audit-log${qs({ before })}`),

  logs: (org: string, p: { project?: string; severity?: string; query?: string; before?: string; after?: string; trace?: string }) =>
    request<LogLine[]>("GET", `/organizations/${org}/logs${qs(p)}`),
  releaseCommits: (org: string, project: string, release: string) =>
    request<Commit[]>("GET", `/organizations/${org}/projects/${encodeURIComponent(project)}/releases/${encodeURIComponent(release)}/commits`),
  deploys: (org: string, project: string, release: string) =>
    request<Deploy[]>("GET", `/organizations/${org}/projects/${encodeURIComponent(project)}/releases/${encodeURIComponent(release)}/deploys`),
  issueCommits: (org: string, id: number | string) =>
    request<{ suspects: SuspectCommit[]; links: SourceLink[] }>("GET", `/organizations/${org}/issues/${id}/commits`),
  repositories: (org: string) => request<Repository[]>("GET", `/organizations/${org}/repositories`),
  saveRepository: (org: string, b: { name: string; url: string; provider?: string }, id?: string) =>
    request<Repository>(id ? "PUT" : "POST", `/organizations/${org}/repositories${id ? `/${id}` : ""}`, b),
  deleteRepository: (org: string, id: string) => request<void>("DELETE", `/organizations/${org}/repositories/${id}`),
  codeMappings: (org: string, project?: string) => request<CodeMapping[]>("GET", `/organizations/${org}/code-mappings${qs({ project })}`),
  saveCodeMapping: (org: string, b: Omit<CodeMapping, "id" | "repository">, id?: string) =>
    request<CodeMapping>(id ? "PUT" : "POST", `/organizations/${org}/code-mappings${id ? `/${id}` : ""}`, b),
  deleteCodeMapping: (org: string, id: string) => request<void>("DELETE", `/organizations/${org}/code-mappings/${id}`),
  explore: (org: string, q: ExploreQuery) => request<ExploreResult>("POST", `/organizations/${org}/explore`, q),
  dashboards: (org: string) => request<Dashboard[]>("GET", `/organizations/${org}/dashboards`),
  dashboard: (org: string, id: string) => request<Dashboard>("GET", `/organizations/${org}/dashboards/${encodeURIComponent(id)}`),
  saveDashboard: (org: string, b: { title: string; widgets: Widget[] }, id?: string) =>
    request<Dashboard>(id ? "PUT" : "POST", `/organizations/${org}/dashboards${id ? `/${encodeURIComponent(id)}` : ""}`, b),
  deleteDashboard: (org: string, id: string) => request<void>("DELETE", `/organizations/${org}/dashboards/${encodeURIComponent(id)}`),
  stats: (org: string, f: { period?: string; category?: string; project?: string }) =>
    request<StatsData>("GET", `/organizations/${org}/stats${qs(f)}`),
  releases: (org: string, project?: string, offset?: number) =>
    request<Release[]>("GET", `/organizations/${org}/releases${qs({ project, offset })}`),
  releaseHealth: (org: string, project: string, release: string, period: HealthPeriod, environment?: string) =>
    request<ReleaseHealth>("GET", `/organizations/${org}/release-health${qs({ project, release, period, environment })}`),
  tokens: (org: string) => request<APIToken[]>("GET", `/organizations/${org}/tokens`),
  createToken: (org: string, body: { name: string; role: string; scopes?: string[]; expiresInDays: number }) =>
    request<{ id: string; token: string }>("POST", `/organizations/${org}/tokens`, body),
  deleteToken: (org: string, id: string) => request<void>("DELETE", `/organizations/${org}/tokens/${id}`),

  inviteInfo: (token: string) =>
    request<{ organization: string; email: string; role: string; accountExists: boolean }>("GET", `/invitations/${token}`),
  acceptInvite: (token: string, name: string, password: string) =>
    request<{ organization: string }>("POST", `/invitations/${token}/accept`, { name, password }),
};

export type InsightModule = "db" | "http" | "cache" | "queue" | "ai";
export interface SpanTotals {
  count: number; errors: number; clientErrors: number; sumMs: number; avgMs: number; p50: number; p95: number; perMinute: number;
  hits: number; reads: number; bytes: number; waitMs: number; tokensIn: number; tokensOut: number; cost: number;
}
export interface Insights {
  totals: SpanTotals;
  series: (SpanTotals & { time: string })[];
  systems: string[];
  groups: (SpanTotals & { group: string; system: string })[];
  transactions: (SpanTotals & { transaction: string; sampleTrace: string })[];
}

export interface MetricName { project: string; name: string; type: "c" | "g" | "d"; unit: string; lastSeen: string }
export interface MetricResult {
  unit: string; type: string; tagKeys: string[];
  series: { group: string; value: number | null; points: { time: string; value: number | null }[] }[];
}

export interface Replay {
  id: string; project: string; startedAt: string; finishedAt: string; durationMs: number; segments: number; bytes: number;
  urls: string[]; errorIds: string[]; traceIds: string[]; release: string; environment: string;
  userId: string; userEmail: string; userIp: string; browser: string; os: string; device: string; type: string;
}

export interface ProfileRow {
  id: string; project: string; transactionId: string; transaction: string; traceId: string; start: string;
  durationMs: number; samples: number; platform: string; release: string; environment: string;
}
export interface FlameNode { name: string; package?: string; line?: number; inApp?: boolean; totalMs: number; selfMs: number; children?: FlameNode[] }
export interface ProfileFunction {
  function: string; package: string; inApp: boolean; selfMs: number; totalMs: number; profiles: number; avgSelfMs: number;
  worstProfile: string; transactions: number;
}
