import { notFound } from "next/navigation";
import { adminConfig, currentAdmin } from "@/lib/admin/server";
import { Login } from "./Login";
import { Panel } from "./Panel";

export default async function AdminHome() {
  const cfg = adminConfig();
  if (!cfg.enabled) notFound();
  const admin = await currentAdmin();
  return admin ? <Panel base={cfg.base} email={admin.email} /> : <Login base={cfg.base} />;
}
