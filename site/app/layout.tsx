import type { Metadata, Viewport } from "next";
import { JsonLd } from "@/components/JsonLd";
import { NAME, SITE, organization, website } from "@/lib/seo";
import "./globals.css";

export const metadata: Metadata = {
  metadataBase: new URL(SITE),
  title: { default: "ErrorLens — Open-Source Error Tracking & Monitoring", template: "%s | ErrorLens" },
  description:
    "Open-source error tracking, performance monitoring, logs, cron and uptime monitoring. Secrets scrubbed before storage. Free hosted plan or self-host on Postgres.",
  applicationName: NAME,
  creator: NAME,
  publisher: NAME,
  category: "technology",
  // Google wants a favicon in multiples of 48 px; /favicon.ico covers crawlers that only ask for that.
  icons: {
    icon: [
      { url: "/favicon.ico", sizes: "16x16 32x32 48x48" },
      { url: "/favicon.svg", type: "image/svg+xml" },
      { url: "/favicon-96.png", sizes: "96x96", type: "image/png" },
      { url: "/icon-192.png", sizes: "192x192", type: "image/png" },
    ],
    apple: "/apple-touch-icon.png",
  },
  manifest: "/manifest.webmanifest",
  openGraph: { siteName: NAME, type: "website", locale: "en_US", images: [{ url: "/og.png", width: 1280, height: 440, alt: NAME }] },
  twitter: { card: "summary_large_image", images: ["/og.png"] },
  robots: { index: true, follow: true, googleBot: { index: true, follow: true, "max-image-preview": "large", "max-snippet": -1, "max-video-preview": -1 } },
  formatDetection: { telephone: false, email: false, address: false },
};

export const viewport: Viewport = {
  themeColor: [
    { media: "(prefers-color-scheme: dark)", color: "#0b0f19" },
    { media: "(prefers-color-scheme: light)", color: "#ffffff" },
  ],
};

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en">
      <body>
        <JsonLd graph={[organization(), website()]} />
        {children}
      </body>
    </html>
  );
}
