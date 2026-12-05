import { createHash, timingSafeEqual } from "node:crypto";
import { NextResponse, type NextRequest } from "next/server";
import { INTERNAL, adminConfig } from "@/lib/admin/config";

// The operator panel answers only on its secret path (ADMIN_PATH), which is rewritten to the internal route.
// The internal route is refused unless the request came through that rewrite (marked with a header derived from
// ADMIN_SECRET, which visitors can't know); refused requests, and the secret path while the panel is off, get the
// site's normal 404 page.
const MARK = "x-el-sa";

function mark(secret: string) {
  return createHash("sha256").update("errorlens-sa-rewrite\0" + secret).digest("hex");
}

function marked(req: NextRequest, secret: string) {
  const got = Buffer.from(req.headers.get(MARK) ?? "");
  const want = Buffer.from(mark(secret));
  return got.length === want.length && timingSafeEqual(got, want);
}

export function proxy(req: NextRequest) {
  const { pathname } = req.nextUrl;
  const cfg = adminConfig();
  if (pathname === INTERNAL || pathname.startsWith(INTERNAL + "/")) {
    if (cfg.enabled && marked(req, cfg.secret)) return NextResponse.next();
    return NextResponse.rewrite(new URL("/__not-found__/", req.url));
  }
  if (!cfg.enabled || (pathname !== cfg.base && !pathname.startsWith(cfg.base + "/"))) {
    return NextResponse.next();
  }
  const url = req.nextUrl.clone();
  url.pathname = INTERNAL + pathname.slice(cfg.base.length);
  const headers = new Headers(req.headers);
  headers.set(MARK, mark(cfg.secret));
  const res = NextResponse.rewrite(url, { request: { headers } });
  res.headers.set("X-Robots-Tag", "noindex, nofollow");
  res.headers.set("Cache-Control", "no-store");
  res.headers.set("Content-Security-Policy", "frame-ancestors 'none'");
  res.headers.set("Referrer-Policy", "no-referrer");
  return res;
}

export const config = {
  matcher: ["/((?!_next/static|_next/image|.*\\.(?:png|svg|ico|txt|xml|webmanifest|jpg|webp)$).*)"],
};
