import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  createConnectQueryKey,
  useMutation,
  useQuery,
} from "@connectrpc/connect-query";
import { Trash2 } from "lucide-react";
import { toast } from "sonner";

import { DashboardService } from "@/gen/pagereport/v1/dashboard_pb";
import { useSession } from "@/hooks/session";
import { errorMessage } from "@/lib/transport";
import { absolute, relative } from "@/lib/format";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";

export function Sessions() {
  const queryClient = useQueryClient();
  const { data: session } = useSession();
  const isAdmin = Boolean(session?.isAdmin);
  const [allUsers, setAllUsers] = useState(false);
  const showAll = isAdmin && allUsers;
  const [pendingRevoke, setPendingRevoke] = useState<{
    id: string;
    current: boolean;
  } | null>(null);

  const { data, isPending, error } = useQuery(
    DashboardService.method.listSessions,
    { all: showAll },
  );

  const revoke = useMutation(DashboardService.method.revokeSession, {
    onSuccess: () => {
      const wasCurrent = pendingRevoke?.current ?? false;
      setPendingRevoke(null);
      if (wasCurrent) {
        // The cookie is dead now; reload from the landing page so no signed-in
        // state survives in the query cache.
        window.location.assign("/");
        return;
      }
      toast.success("Session revoked");
      queryClient.invalidateQueries({
        queryKey: createConnectQueryKey({
          schema: DashboardService.method.listSessions,
          cardinality: undefined,
        }),
      });
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const sessions = data?.sessions ?? [];

  return (
    <div className="space-y-6">
      <div className="flex items-start justify-between gap-4">
        <div>
          <h1 className="font-heading text-xl font-semibold tracking-tight">
            Sessions
          </h1>
          <p className="mt-1 text-xs/relaxed text-muted-foreground">
            Browsers signed in to your account. Revoking a session signs that
            browser out immediately.
          </p>
        </div>
        {isAdmin && (
          <Button
            variant={showAll ? "default" : "outline"}
            aria-pressed={showAll}
            onClick={() => setAllUsers((v) => !v)}
          >
            All users
          </Button>
        )}
      </div>

      <Card className="py-0">
        {isPending ? (
          <div className="space-y-2 p-4">
            <Skeleton className="h-7 w-full" />
            <Skeleton className="h-7 w-full" />
          </div>
        ) : error ? (
          <Empty>
            <EmptyHeader>
              <EmptyTitle>Could not load sessions</EmptyTitle>
              <EmptyDescription>{errorMessage(error)}</EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : sessions.length === 0 ? (
          <Empty>
            <EmptyHeader>
              <EmptyTitle>No active sessions</EmptyTitle>
            </EmptyHeader>
          </Empty>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Device</TableHead>
                {showAll && <TableHead>Identity</TableHead>}
                <TableHead>Created</TableHead>
                <TableHead>Last seen</TableHead>
                <TableHead>Expires</TableHead>
                <TableHead className="text-right">Actions</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {sessions.map((s) => (
                <TableRow key={s.id}>
                  <TableCell className="max-w-72">
                    {/* User agents are client-supplied: text node only. */}
                    <span className="block truncate" title={s.userAgent}>
                      {s.userAgent || "Unknown device"}
                    </span>
                    {s.current && (
                      <span className="mt-1 inline-block">
                        <Badge>This session</Badge>
                      </span>
                    )}
                  </TableCell>
                  {showAll && (
                    <TableCell className="text-muted-foreground">
                      {s.email || s.login || s.subject}
                    </TableCell>
                  )}
                  <TableCell className="whitespace-nowrap text-muted-foreground">
                    <span title={absolute(s.createdAt)}>
                      {relative(s.createdAt)}
                    </span>
                  </TableCell>
                  <TableCell className="whitespace-nowrap text-muted-foreground">
                    {relative(s.lastSeenAt)}
                  </TableCell>
                  <TableCell className="whitespace-nowrap text-muted-foreground">
                    {absolute(s.expiresAt)}
                  </TableCell>
                  <TableCell>
                    <div className="flex items-center justify-end gap-1">
                      <Tooltip>
                        <TooltipTrigger
                          render={
                            <Button
                              variant="ghost"
                              size="icon-sm"
                              className="hover:text-destructive"
                              aria-label="Revoke session"
                              onClick={() =>
                                setPendingRevoke({
                                  id: s.id,
                                  current: s.current,
                                })
                              }
                            />
                          }
                        >
                          <Trash2 />
                        </TooltipTrigger>
                        <TooltipContent>Revoke session</TooltipContent>
                      </Tooltip>
                    </div>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Card>

      <AlertDialog
        open={pendingRevoke !== null}
        onOpenChange={(open) => !open && setPendingRevoke(null)}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Revoke session</AlertDialogTitle>
            <AlertDialogDescription>
              {pendingRevoke?.current
                ? "This is the session you are using. You will be signed out."
                : "The browser using this session is signed out immediately."}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={revoke.isPending}
              onClick={() =>
                pendingRevoke && revoke.mutate({ id: pendingRevoke.id })
              }
            >
              Revoke
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
