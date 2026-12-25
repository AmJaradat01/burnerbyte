"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { createWebhookBody, rotateSecretBody, updateWebhookBody } from "@/lib/webhook-health";
import { removeFromCachedPage, restoreCachedPage } from "@/hooks/optimistic-remove";
import type { PaginatedResponse, Webhook, WebhookSummary } from "@/types";

/** One attempt to deliver an event, as the deliveries endpoint returns it. */
export interface DeliveryLog {
  id: string;
  event: string;
  response_status?: number;
  response_time_ms?: number;
  success: boolean;
  attempt: number;
  created_at: string;
}

/** Delivery totals of one webhook. */
export interface WebhookStats {
  total_deliveries: number;
  success_count: number;
  failure_count: number;
  success_rate: number;
  avg_response_time_ms: number;
  last_delivery_at?: string;
}

export const webhookKeys = {
  all: ["webhooks"] as const,
  page: (teamId: string | undefined, page: number) => ["webhooks", teamId, page] as const,
  stats: (webhookId: string) => ["webhook-stats", webhookId] as const,
  deliveries: (webhookId: string, page: number) => ["webhook-deliveries", webhookId, page] as const,
};

const base = (orgId: string, teamId: string) => `/orgs/${orgId}/teams/${teamId}/webhooks`;
const errMsg = (err: unknown, fallback: string) => (err instanceof Error ? err.message : fallback);

/** One page (20) of a team's webhooks, with the summary of all of them. */
export function useWebhooks(orgId: string | undefined, teamId: string | undefined, page: number) {
  return useQuery({
    queryKey: webhookKeys.page(teamId, page),
    queryFn: () => api.get<PaginatedResponse<Webhook> & { summary?: WebhookSummary }>(base(orgId!, teamId!), { page: String(page), per_page: "20" }),
    enabled: !!orgId && !!teamId,
  });
}

/** Delivery totals, fetched once a row is expanded. */
export function useWebhookStats(orgId: string, teamId: string, webhookId: string, enabled: boolean) {
  return useQuery({
    queryKey: webhookKeys.stats(webhookId),
    queryFn: () => api.get<WebhookStats>(`${base(orgId, teamId)}/${webhookId}/stats`),
    enabled,
    staleTime: 30000,
  });
}

/** One page (10) of a webhook's delivery log, newest first. */
export function useWebhookDeliveries(orgId: string, teamId: string, webhookId: string, page: number) {
  return useQuery({
    queryKey: webhookKeys.deliveries(webhookId, page),
    queryFn: () => api.get<PaginatedResponse<DeliveryLog>>(
      `${base(orgId, teamId)}/${webhookId}/deliveries`,
      { page: String(page), per_page: "10" },
    ),
  });
}

/** Turns a webhook on or off. */
export function useToggleWebhook(orgId: string, teamId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, active }: { id: string; active: boolean }) => api.patch(`${base(orgId, teamId)}/${id}`, { active }),
    onSuccess: (_res, { active }) => {
      qc.invalidateQueries({ queryKey: webhookKeys.all });
      toast.success(active ? "Webhook enabled" : "Webhook disabled");
    },
    onError: (err) => toast.error(errMsg(err, "Failed")),
  });
}

/** Deletes a webhook; the row disappears at once and returns if refused. */
export function useDeleteWebhook(orgId: string, teamId: string, page: number) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.del(`${base(orgId, teamId)}/${id}`),
    onMutate: (id) => removeFromCachedPage<Webhook>(qc, webhookKeys.all, webhookKeys.page(teamId, page), id),
    onError: (err, _id, ctx) => {
      restoreCachedPage(qc, ctx);
      toast.error(errMsg(err, "Failed"));
    },
    onSettled: () => qc.invalidateQueries({ queryKey: webhookKeys.all }),
    onSuccess: () => toast.success("Webhook deleted"),
  });
}

/** Creates a webhook; the response carries its signing secret, shown once. */
export function useCreateWebhook(orgId: string, teamId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ url, events }: { url: string; events: string[] }) => api.post<Webhook>(base(orgId, teamId), createWebhookBody(url, events)),
    onSuccess: () => qc.invalidateQueries({ queryKey: webhookKeys.all }),
    onError: (err) => toast.error(errMsg(err, "Failed")),
  });
}

/** Saves the endpoint URL and events (only what changed). */
export function useUpdateWebhook(orgId: string, teamId: string, webhook: Webhook) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ url, events }: { url: string; events: string[] }) =>
      api.patch(`${base(orgId, teamId)}/${webhook.id}`, updateWebhookBody(webhook, url, events)),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: webhookKeys.all });
      toast.success("Webhook updated");
    },
    onError: (err) => toast.error(errMsg(err, "Failed to update webhook")),
  });
}

/**
 * Replaces the signing secret. With an overlap (hours), the old secret keeps
 * signing alongside the new one until it ends. The response carries the new
 * secret, shown once.
 */
export function useRotateWebhookSecret(orgId: string, teamId: string, webhookId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (overlapHours: number) => api.post<Webhook>(`${base(orgId, teamId)}/${webhookId}/rotate-secret`, rotateSecretBody(overlapHours)),
    onSuccess: () => qc.invalidateQueries({ queryKey: webhookKeys.all }),
    onError: (err) => toast.error(errMsg(err, "Failed to rotate the secret")),
  });
}
