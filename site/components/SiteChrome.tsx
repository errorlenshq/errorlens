import Link from "next/link";
import { FRAMEWORKS, PRODUCT_PAGES } from "@/lib/landing";

/** The website's header and footer around every public page. */
export function SiteChrome({ children }: { children: React.ReactNode }) {
  return (
    <>
      <a href="#main" className="skip">Skip to content</a>
      <header className="site-header">
        <div className="wrap header-row">
          <Link href="/" className="logo" aria-label="ErrorLens home">
            <img src="/favicon.svg" alt="" width={26} height={26} />
            <span>Error<span className="brand-lens">Lens</span></span>
          </Link>
          <nav className="main-nav" aria-label="Main">
            <Link href="/error-tracking/">Error tracking</Link>
            <Link href="/apm/">Performance</Link>
            <Link href="/docs/">Docs</Link>
            <Link href="/pricing/">Pricing</Link>
            <a href="https://github.com/errorlenshq/errorlens" rel="noopener">GitHub</a>
          </nav>
          <div className="auth-links">
            <a href="/login" className="btn ghost" rel="nofollow">Sign in</a>
            <a href="/signup" className="btn" rel="nofollow">Sign up</a>
          </div>
        </div>
      </header>
      <div id="main">{children}</div>
      <footer className="site-footer">
        <div className="wrap footer-grid">
          <div>
            <div className="logo small">
              <img src="/favicon.svg" alt="" width={20} height={20} />
              <span>Error<span className="brand-lens">Lens</span></span>
            </div>
            <p className="muted">Open-source error tracking, performance monitoring and logs. Your errors, your servers, your eyes only.</p>
          </div>
          <div>
            <h4>Product</h4>
            <Link href="/error-tracking/">Error tracking</Link>
            {PRODUCT_PAGES.map((p) => <Link key={p.path} href={p.path}>{p.nav}</Link>)}
            <Link href="/pricing/">Pricing</Link>
          </div>
          <div>
            <h4>Error tracking for</h4>
            {FRAMEWORKS.map((f) => <Link key={f.path} href={f.path}>{f.nav}</Link>)}
          </div>
          <div>
            <h4>Docs</h4>
            <Link href="/docs/quickstart/">Quick start</Link>
            <Link href="/docs/python/">Python SDK</Link>
            <Link href="/docs/javascript-node/">Node.js SDK</Link>
            <Link href="/docs/javascript-browser/">Browser SDK</Link>
            <Link href="/docs/opentelemetry/">OpenTelemetry</Link>
            <Link href="/docs/self-hosting/">Self-hosting</Link>
            <Link href="/docs/data-scrubbing/">Data scrubbing</Link>
          </div>
          <div>
            <h4>Company</h4>
            <a href="https://github.com/errorlenshq" rel="noopener">GitHub</a>
            <a href="mailto:hello@errorlens.io">Contact</a>
            <Link href="/terms/">Terms of Service</Link>
            <Link href="/privacy/">Privacy Policy</Link>
            <a href="mailto:security@errorlens.io">Report a vulnerability</a>
          </div>
        </div>
        <div className="wrap legal-line muted">© {new Date().getFullYear()} ErrorLens. Server licensed AGPL-3.0, SDKs MIT.</div>
      </footer>
    </>
  );
}
