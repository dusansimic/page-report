import { useQuery } from "@connectrpc/connect-query";

import { DashboardService } from "@/gen/pagereport/v1/dashboard_pb";
import type { GetSessionResponse } from "@/gen/pagereport/v1/dashboard_pb";

/**
 * GetSession is safe to call while logged out — it answers with
 * `authenticated: false` rather than an error — so every screen can start from
 * it without a separate "are we logged in" path.
 */
export function useSession() {
  return useQuery(DashboardService.method.getSession, {}, { staleTime: 30_000 });
}

/** True once the session is loaded and allowed to use the dashboard. */
export function isSignedIn(session: GetSessionResponse | undefined): boolean {
  return Boolean(session?.authenticated && session.allowed);
}
