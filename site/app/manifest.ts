import type { MetadataRoute } from "next";
import { NAME, TAGLINE } from "@/lib/seo";

export const dynamic = "force-static";

// Names and icons for browsers, "add to home screen" and search engines.
export default function manifest(): MetadataRoute.Manifest {
  return {
    name: NAME,
    short_name: NAME,
    description: TAGLINE,
    start_url: "/",
    display: "browser",
    background_color: "#0b0f19",
    theme_color: "#0b0f19",
    icons: [
      { src: "/icon-192.png", sizes: "192x192", type: "image/png" },
      { src: "/icon-512.png", sizes: "512x512", type: "image/png" },
      { src: "/favicon.svg", sizes: "any", type: "image/svg+xml" },
    ],
  };
}
