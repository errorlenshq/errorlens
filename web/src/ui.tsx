// Small shared UI pieces.

export function timeAgo(iso: string): string {
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 60) return "just now";
  const units: [number, string][] = [[60, "min"], [3600, "hr"], [86400, "day"], [2592000, "mo"], [31536000, "yr"]];
  for (let i = units.length - 1; i >= 0; i--) {
    const [size, name] = units[i];
    if (s >= size) {
      const n = Math.floor(s / size);
      return `${n} ${name}${n > 1 && name !== "min" && name !== "hr" ? "s" : ""} ago`;
    }
  }
  return "just now";
}

export function TimeAgo({ iso }: { iso: string }) {
  return <time dateTime={iso} title={new Date(iso).toLocaleString()}>{timeAgo(iso)}</time>;
}

export function formatCount(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 10_000) return `${Math.round(n / 1000)}k`;
  if (n >= 1000) return `${(n / 1000).toFixed(1)}k`;
  return String(n);
}

export function Level({ level }: { level: string }) {
  return <span className={`level level-${level}`} title={level} aria-label={level} />;
}

/** Bar chart of counts; used as a sparkline in lists and a chart on detail pages. */
export function Bars({ data, height = 28, label }: { data: number[]; height?: number; label: string }) {
  const max = Math.max(1, ...data);
  const w = 100 / Math.max(1, data.length);
  return (
    <svg className="bars" viewBox={`0 0 100 ${height}`} preserveAspectRatio="none" height={height} role="img" aria-label={label}>
      {data.map((n, i) => {
        const h = n === 0 ? 0 : Math.max(1.5, (n / max) * height);
        return (
          <rect key={i} x={i * w + w * 0.12} width={w * 0.76} y={height - h} height={h}>
            <title>{n}</title>
          </rect>
        );
      })}
    </svg>
  );
}

export function Empty({ title, children }: { title: string; children?: React.ReactNode }) {
  return (
    <div className="card empty">
      <strong>{title}</strong>
      {children && <div className="muted">{children}</div>}
    </div>
  );
}

/** Lines over time, one per series; gaps where a value is missing. */
export function LineChart({ series, height = 160, label, format }: {
  series: { name: string; values: (number | null)[] }[]; height?: number; label: string; format: (n: number) => string;
}) {
  const all = series.flatMap((s) => s.values.filter((v): v is number => v !== null));
  if (all.length === 0) return <p className="muted small">No data in this period.</p>;
  const max = Math.max(...all, 0);
  const min = Math.min(...all, 0);
  const span = max - min || 1;
  const n = Math.max(2, ...series.map((s) => s.values.length));
  const x = (i: number) => (i / (n - 1)) * 100;
  const y = (v: number) => height - 4 - ((v - min) / span) * (height - 8);
  return (
    <div className="line-chart">
      <div className="line-axis muted small"><span>{format(max)}</span><span>{format(min)}</span></div>
      <svg viewBox={`0 0 100 ${height}`} preserveAspectRatio="none" height={height} role="img" aria-label={label}>
        {series.map((s, si) => {
          let d = "";
          s.values.forEach((v, i) => {
            if (v === null) return;
            const prev = i > 0 ? s.values[i - 1] : null;
            d += `${prev === null || i === 0 ? "M" : "L"}${x(i).toFixed(2)},${y(v).toFixed(2)} `;
          });
          const dots = s.values.map((v, i) => (v !== null && (i === 0 || s.values[i - 1] === null) && (i === s.values.length - 1 || s.values[i + 1] === null)
            ? <circle key={i} cx={x(i)} cy={y(v)} r={1.2} className={`series-${si % 10}`} /> : null));
          return <g key={s.name}><path d={d} className={`series-${si % 10}`} vectorEffect="non-scaling-stroke" />{dots}</g>;
        })}
      </svg>
    </div>
  );
}
