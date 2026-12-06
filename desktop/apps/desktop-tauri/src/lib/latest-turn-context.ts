import type {
  ContextCompactionMark,
  MessageUsage,
  ModelInfo,
  ProviderPublic,
  UiMessage,
} from "@pi-desktop/shared";
import {
  assistantTurnResponseDuration,
  assistantTurnResponseOutputIsEstimated,
  assistantTurnResponseOutputTokens,
  assistantTurnTools,
  assistantTurnUsage,
  buildTranscriptEntries,
  type AssistantTurnEntry,
} from "./assistant-turns";
import { latestMessageUsage, resolveContextWindow } from "./context-usage";

export type LatestTurnContextInspector = {
  usage: MessageUsage;
  turnUsage: MessageUsage;
  contextWindow: number;
  tools: UiMessage[];
  responseDurationMs?: number;
  responseOutputTokens?: number;
  responseOutputEstimated: boolean;
};

/**
 * Fallback identity for turns whose transcript row predates per-message
 * provider/model attribution. The active session still knows which binding it
 * is using, so the ring must not fall back to the generic 128k default.
 */
export type ContextModelFallback = {
  providerId?: string;
  modelId?: string;
};

/**
 * The composer inspector always mirrors the newest assistant turn that
 * reported usage, so a later streaming turn without totals does not steal
 * the previous ring's tools or throughput.
 */
export function latestTurnContextInspector(
  messages: UiMessage[],
  providerModels: Record<string, ModelInfo[]>,
  providers: ProviderPublic[],
  compactions: readonly ContextCompactionMark[] = [],
  fallback?: ContextModelFallback,
): LatestTurnContextInspector | undefined {
  // Delegate rows carry their own usage; remaining capacity is a parent-session
  // number, so those snapshots must not steal the composer ring.
  const parentMessages = messages.filter((message) => !message.parentToolCallId);
  const latestUsage = latestMessageUsage(parentMessages);
  if (!latestUsage) return undefined;

  const turns = buildTranscriptEntries(messages, compactions).entries.filter(
    (entry): entry is AssistantTurnEntry => entry.kind === "assistant-turn",
  );
  const latestTurn =
    [...turns].reverse().find((turn) => assistantTurnUsage(turn)) ??
    turns.at(-1);
  const latestUsageMessage = [...parentMessages]
    .reverse()
    .find((message) => message.usage);

  // Older transcripts record the provider's wire family (`openai`) instead of
  // the desktop provider row id. That id cannot resolve a model binding, so it
  // would silently fall back to the generic 128k window. Prefer the session's
  // known provider/model whenever the message attribution is not a real row.
  const messageProviderId = latestUsageMessage?.providerId;
  const messageModelId = latestUsageMessage?.modelId;
  const knownProviderId =
    messageProviderId && providers.some((provider) => provider.id === messageProviderId)
      ? messageProviderId
      : undefined;
  const providerId = knownProviderId ?? fallback?.providerId ?? messageProviderId;
  const modelId =
    knownProviderId === undefined && fallback?.modelId
      ? fallback.modelId
      : (messageModelId ?? fallback?.modelId);

  return {
    // Occupancy and provider cache/input/output use this last request.
    // turnUsage remains the visual-turn sum for completed-turn speed.
    usage: latestUsage,
    turnUsage:
      (latestTurn ? assistantTurnUsage(latestTurn) : undefined) ?? latestUsage,
    contextWindow: resolveContextWindow(
      providerId,
      modelId,
      providerModels,
      providers,
    ),
    tools: latestTurn ? assistantTurnTools(latestTurn) : [],
    responseDurationMs: latestTurn
      ? assistantTurnResponseDuration(latestTurn)
      : undefined,
    responseOutputTokens: latestTurn
      ? assistantTurnResponseOutputTokens(latestTurn)
      : undefined,
    responseOutputEstimated: latestTurn
      ? assistantTurnResponseOutputIsEstimated(latestTurn)
      : false,
  };
}
