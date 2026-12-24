"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, Download, FileText, Search } from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import { Input } from "@multica/ui/components/ui/input";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { paths } from "@multica/core/paths";
import { platformApi } from "@multica/core/tenant/api";
import {
  platformContentAgentsOptions,
  platformContentAgentRunsOptions,
  platformContentAttachmentsOptions,
  platformContentAutopilotRunsOptions,
  platformContentAutopilotsOptions,
  platformContentChatMessagesOptions,
  platformContentChatSessionsOptions,
  platformContentDocsOptions,
  platformContentIssueCommentsOptions,
  platformContentIssuesOptions,
  platformContentProjectsOptions,
  platformContentSearchOptions,
  platformContentWorkspaceOptions,
  platformContentWorkspacesOptions,
  platformPersonalAgentMessagesOptions,
  platformPersonalAgentRunsOptions,
  platformPersonalAgentSessionsOptions,
  platformPersonalAgentsOptions,
  platformTenantAgentMessagesOptions,
  platformTenantAgentSessionsOptions,
  platformTenantContentAgentsOptions,
} from "@multica/core/tenant/queries";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import {
  EmptyBlock,
  ErrorNotice,
  InlineSpinner,
  LoadingBlock,
  PageHeader,
  ScopeBadge,
  formatDateTime,
} from "../tenant/shared";
import { PlatformGate, PlatformShell } from "./shared";

function ReadOnlyBanner() {
  const { t } = useT("tenant");
  return (
    <div className="flex flex-col gap-1 rounded-card border border-border bg-muted/40 px-4 py-3 text-body">
      <p className="font-medium">{t(($) => $.platform.content.banner)}</p>
      <p className="text-caption text-muted-foreground">
        {t(($) => $.platform.content.sensitiveNote)}
      </p>
    </div>
  );
}

function QuerySection<T>({
  title,
  query,
  empty,
  children,
}: {
  title: string;
  query: { isLoading: boolean; error: unknown; data?: T; refetch: () => Promise<unknown> };
  empty: string;
  children: (data: T) => React.ReactNode;
}) {
  const emptyNode = <EmptyBlock title={empty} />;
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-body">{title}</CardTitle>
      </CardHeader>
      <CardContent>
        {query.isLoading ? (
          <LoadingBlock />
        ) : query.error ? (
          <ErrorNotice error={query.error} onRetry={() => void query.refetch()} />
        ) : query.data ? (
          children(query.data)
        ) : (
          emptyNode
        )}
      </CardContent>
    </Card>
  );
}

function isNonEmpty<T>(list: T[]): boolean {
  return list.length > 0;
}

function ListShell({ children }: { children: React.ReactNode }) {
  return <ul className="divide-y divide-border text-body">{children}</ul>;
}

function ListRow({
  title,
  meta,
  onClick,
  selected,
  trailing,
}: {
  title: React.ReactNode;
  meta?: React.ReactNode;
  onClick?: () => void;
  selected?: boolean;
  trailing?: React.ReactNode;
}) {
  const content = (
    <div className="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-2">
      <div className="min-w-0">
        <div className="truncate font-medium">{title}</div>
        {meta ? <div className="truncate text-caption text-muted-foreground">{meta}</div> : null}
      </div>
      {trailing}
    </div>
  );
  return (
    <li className={selected ? "bg-accent/50" : undefined}>
      {onClick ? (
        <button
          type="button"
          onClick={onClick}
          className="flex w-full items-center gap-2 px-2 py-2 text-left hover:bg-muted"
        >
          {content}
        </button>
      ) : (
        <div className="flex items-center gap-2 px-2 py-2">{content}</div>
      )}
    </li>
  );
}

function SearchPanel({ tenantId }: { tenantId: string }) {
  const { t } = useT("tenant");
  const [input, setInput] = React.useState("");
  const [submitted, setSubmitted] = React.useState("");
  const search = useQuery({
    ...platformContentSearchOptions(tenantId, submitted),
    enabled: submitted.trim().length > 0,
  });
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-body">{t(($) => $.common.search)}</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <form
          className="flex gap-2"
          onSubmit={(event) => {
            event.preventDefault();
            setSubmitted(input.trim());
          }}
        >
          <div className="relative flex-1">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              value={input}
              onChange={(e) => setInput(e.target.value)}
              placeholder={t(($) => $.platform.content.searchPlaceholder)}
              className="pl-8"
              aria-label={t(($) => $.common.search)}
            />
          </div>
          <Button type="submit" variant="outline">
            {t(($) => $.common.search)}
          </Button>
        </form>
        {submitted ? (
          search.isLoading ? (
            <LoadingBlock />
          ) : search.error ? (
            <ErrorNotice error={search.error} onRetry={() => void search.refetch()} />
          ) : (search.data?.items.length ?? 0) === 0 ? (
            <EmptyBlock title={t(($) => $.platform.content.noItems)} />
          ) : (
            <div className="flex flex-col gap-1">
              <div className="text-label font-medium">{t(($) => $.platform.content.searchResults)}</div>
              <ListShell>
                {(search.data?.items ?? []).map((item) => (
                  <ListRow
                    key={`${item.type}-${item.id}`}
                    title={
                      <span className="flex items-center gap-2">
                        <Badge variant="neutral">{item.type}</Badge>
                        {item.title || item.id}
                      </span>
                    }
                    meta={item.snippet}
                  />
                ))}
              </ListShell>
            </div>
          )
        ) : null}
      </CardContent>
    </Card>
  );
}

/** Tenant-level content landing: workspaces, tenant agents, personal agents, search. */
export function PlatformContentPage({ tenantId }: { tenantId: string }) {
  const { t } = useT("tenant");
  const workspaces = useQuery(platformContentWorkspacesOptions(tenantId));
  const tenantAgents = useQuery(platformTenantContentAgentsOptions(tenantId));
  const personalAgents = useQuery(platformPersonalAgentsOptions(tenantId));

  return (
    <PlatformGate>
      <PlatformShell>
        <PageHeader
          back={
            <AppLink
              href={paths.platformTenant(tenantId)}
              className="inline-flex items-center gap-1 hover:underline"
            >
              <ArrowLeft className="size-3.5" />
              {t(($) => $.platform.content.backToTenants)}
            </AppLink>
          }
          title={t(($) => $.platform.content.title)}
          subtitle={t(($) => $.platform.content.subtitle)}
        />
        <ReadOnlyBanner />
        <SearchPanel tenantId={tenantId} />

        <QuerySection
          title={t(($) => $.platform.content.workspaces)}
          query={workspaces}
          empty={t(($) => $.platform.content.noWorkspaces)}
        >
          {(data) =>
            data.items.length === 0 ? (
              <EmptyBlock title={t(($) => $.platform.content.noWorkspaces)} />
            ) : (
              <ListShell>
                {data.items.map((ws) => (
                  <ListRow
                    key={ws.id}
                    title={ws.name || ws.id}
                    meta={`${ws.slug} · ${ws.member_count} ${t(($) => $.tenant.memberCount)}`}
                    trailing={
                      <Button
                        variant="outline"
                        size="sm"
                        render={<AppLink href={paths.platformContentWorkspace(tenantId, ws.id)} />}
                        nativeButton={false}
                      >
                        {t(($) => $.platform.content.openWorkspace)}
                      </Button>
                    }
                  />
                ))}
              </ListShell>
            )
          }
        </QuerySection>

        <QuerySection
          title={t(($) => $.platform.content.tenantAgents)}
          query={tenantAgents}
          empty={t(($) => $.platform.content.noItems)}
        >
          {(data) =>
            data.items.length === 0 ? (
              <EmptyBlock title={t(($) => $.platform.content.noItems)} />
            ) : (
              <ListShell>
                {data.items.map((agent) => (
                  <ListRow
                    key={agent.id}
                    title={agent.name || agent.id}
                    meta={
                      <span className="flex items-center gap-2">
                        <ScopeBadge scope={agent.scope_type} />
                        {agent.description}
                      </span>
                    }
                    trailing={
                      <Button
                        variant="outline"
                        size="sm"
                        render={<AppLink href={paths.platformContentAgent(tenantId, agent.id)} />}
                        nativeButton={false}
                      >
                        {t(($) => $.common.open)}
                      </Button>
                    }
                  />
                ))}
              </ListShell>
            )
          }
        </QuerySection>

        <QuerySection
          title={t(($) => $.platform.content.personalAgents)}
          query={personalAgents}
          empty={t(($) => $.platform.content.noItems)}
        >
          {(data) =>
            data.items.length === 0 ? (
              <EmptyBlock title={t(($) => $.platform.content.noItems)} />
            ) : (
              <ListShell>
                {data.items.map((agent) => (
                  <ListRow
                    key={agent.id}
                    title={agent.name || agent.id}
                    meta={agent.description}
                    trailing={
                      <Button
                        variant="outline"
                        size="sm"
                        render={
                          <AppLink href={paths.platformContentPersonalAgent(tenantId, agent.id)} />
                        }
                        nativeButton={false}
                      >
                        {t(($) => $.common.open)}
                      </Button>
                    }
                  />
                ))}
              </ListShell>
            )
          }
        </QuerySection>
      </PlatformShell>
    </PlatformGate>
  );
}

function RunList({
  runs,
}: {
  runs: { id: string; status: string; summary?: string | null; created_at: string; error?: string | null }[];
}) {
  const { t } = useT("tenant");
  if (runs.length === 0) return <EmptyBlock title={t(($) => $.platform.content.noItems)} />;
  return (
    <ListShell>
      {runs.map((run) => (
        <ListRow
          key={run.id}
          title={
            <span className="flex items-center gap-2">
              <Badge variant={run.status === "completed" || run.status === "succeeded" ? "success" : "neutral"}>
                {run.status}
              </Badge>
              <span className="font-mono text-caption">{run.id}</span>
            </span>
          }
          meta={run.summary || run.error || formatDateTime(run.created_at)}
        />
      ))}
    </ListShell>
  );
}

function MessageList({
  messages,
}: {
  messages: { id: string; role: string; content?: string | null; created_at: string }[];
}) {
  const { t } = useT("tenant");
  if (messages.length === 0) return <EmptyBlock title={t(($) => $.platform.content.noItems)} />;
  return (
    <ul className="flex flex-col gap-2 text-body">
      {messages.map((message) => (
        <li key={message.id} className="rounded-button bg-muted/40 p-2">
          <div className="flex items-center gap-2 text-caption text-muted-foreground">
            <Badge variant="neutral">{message.role}</Badge>
            {formatDateTime(message.created_at)}
          </div>
          <div className="mt-1 whitespace-pre-wrap">{message.content ?? "—"}</div>
        </li>
      ))}
    </ul>
  );
}

/** Workspace-scoped read-only content browser. */
export function PlatformContentWorkspacePage({
  tenantId,
  workspaceId,
}: {
  tenantId: string;
  workspaceId: string;
}) {
  const { t } = useT("tenant");
  const workspace = useQuery(platformContentWorkspaceOptions(tenantId, workspaceId));
  const projects = useQuery(platformContentProjectsOptions(tenantId, workspaceId));
  const issues = useQuery(platformContentIssuesOptions(tenantId, workspaceId));
  const docs = useQuery(platformContentDocsOptions(tenantId, workspaceId));
  const sessions = useQuery(platformContentChatSessionsOptions(tenantId, workspaceId));
  const agents = useQuery(platformContentAgentsOptions(tenantId, workspaceId));
  const autopilots = useQuery(platformContentAutopilotsOptions(tenantId, workspaceId));
  const attachments = useQuery(platformContentAttachmentsOptions(tenantId, workspaceId));

  const [selectedIssue, setSelectedIssue] = React.useState<string | null>(null);
  const [selectedSession, setSelectedSession] = React.useState<string | null>(null);
  const [selectedAgent, setSelectedAgent] = React.useState<string | null>(null);
  const [selectedAutopilot, setSelectedAutopilot] = React.useState<string | null>(null);
  const [selectedDoc, setSelectedDoc] = React.useState<string | null>(null);
  const [downloading, setDownloading] = React.useState<string | null>(null);
  const [downloadError, setDownloadError] = React.useState<unknown>(null);

  const comments = useQuery(
    platformContentIssueCommentsOptions(tenantId, workspaceId, selectedIssue ?? ""),
  );
  const messages = useQuery(
    platformContentChatMessagesOptions(tenantId, workspaceId, selectedSession ?? ""),
  );
  const runs = useQuery(
    platformContentAgentRunsOptions(tenantId, workspaceId, selectedAgent ?? ""),
  );
  const autopilotRuns = useQuery(
    platformContentAutopilotRunsOptions(tenantId, workspaceId, selectedAutopilot ?? ""),
  );

  async function downloadAttachment(attachmentId: string, filename: string) {
    setDownloadError(null);
    setDownloading(attachmentId);
    try {
      const blob = await platformApi.downloadWorkspaceAttachment(
        tenantId,
        workspaceId,
        attachmentId,
      );
      const url = URL.createObjectURL(blob);
      const anchor = document.createElement("a");
      anchor.href = url;
      anchor.download = filename || attachmentId;
      anchor.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      setDownloadError(err);
    } finally {
      setDownloading(null);
    }
  }

  const docItem = selectedDoc
    ? (docs.data?.items ?? []).find((d) => d.id === selectedDoc) ?? null
    : null;

  return (
    <PlatformGate>
      <PlatformShell>
        <PageHeader
          back={
            <AppLink
              href={paths.platformContent(tenantId)}
              className="inline-flex items-center gap-1 hover:underline"
            >
              <ArrowLeft className="size-3.5" />
              {t(($) => $.platform.content.title)}
            </AppLink>
          }
          title={workspace.data?.name || workspaceId}
          subtitle={workspace.data?.slug}
        />
        <ReadOnlyBanner />

        <Tabs defaultValue="issues" className="flex flex-col gap-4">
          <TabsList className="flex-wrap">
            <TabsTrigger value="projects">{t(($) => $.platform.content.projects)}</TabsTrigger>
            <TabsTrigger value="issues">{t(($) => $.platform.content.issues)}</TabsTrigger>
            <TabsTrigger value="docs">{t(($) => $.platform.content.docs)}</TabsTrigger>
            <TabsTrigger value="chats">{t(($) => $.platform.content.chatSessions)}</TabsTrigger>
            <TabsTrigger value="agents">{t(($) => $.platform.content.agents)}</TabsTrigger>
            <TabsTrigger value="autopilots">{t(($) => $.platform.content.autopilots)}</TabsTrigger>
            <TabsTrigger value="attachments">{t(($) => $.platform.content.attachments)}</TabsTrigger>
          </TabsList>

          <TabsContent value="projects">
            <QuerySection
              title={t(($) => $.platform.content.projects)}
              query={projects}
              empty={t(($) => $.platform.content.noItems)}
            >
              {(data) =>
                isNonEmpty(data.items) ? (
                  <ListShell>
                    {data.items.map((project) => (
                      <ListRow
                        key={project.id}
                        title={project.title || project.id}
                        meta={project.description}
                        trailing={
                          <span className="flex items-center gap-2">
                            {project.legacy_access ? (
                              <Badge variant="warning">{t(($) => $.workspace.legacyAccessBadge)}</Badge>
                            ) : null}
                            <Badge variant="neutral">{project.visibility || project.status}</Badge>
                          </span>
                        }
                      />
                    ))}
                  </ListShell>
                ) : (
                  <EmptyBlock title={t(($) => $.platform.content.noItems)} />
                )
              }
            </QuerySection>
          </TabsContent>

          <TabsContent value="issues">
            <QuerySection
              title={t(($) => $.platform.content.issues)}
              query={issues}
              empty={t(($) => $.platform.content.noItems)}
            >
              {(data) =>
                isNonEmpty(data.items) ? (
                  <div className="flex flex-col gap-4">
                    <ListShell>
                      {data.items.map((issue) => (
                        <ListRow
                          key={issue.id}
                          title={`${issue.identifier ? `${issue.identifier} · ` : ""}${issue.title || issue.id}`}
                          meta={formatDateTime(issue.updated_at || issue.created_at)}
                          selected={selectedIssue === issue.id}
                          onClick={() => setSelectedIssue(issue.id)}
                          trailing={<Badge variant="neutral">{issue.status}</Badge>}
                        />
                      ))}
                    </ListShell>
                    {selectedIssue ? (
                      <div className="rounded-card border border-border p-3">
                        <div className="mb-2 text-label font-medium">
                          {t(($) => $.platform.content.comments)}
                        </div>
                        {comments.isLoading ? (
                          <LoadingBlock />
                        ) : comments.error ? (
                          <ErrorNotice error={comments.error} onRetry={() => void comments.refetch()} />
                        ) : (comments.data?.items.length ?? 0) === 0 ? (
                          <EmptyBlock title={t(($) => $.platform.content.noItems)} />
                        ) : (
                          <ul className="flex flex-col gap-2 text-body">
                            {(comments.data?.items ?? []).map((comment) => (
                              <li key={comment.id} className="rounded-button bg-muted/40 p-2">
                                <div className="text-caption text-muted-foreground">
                                  {comment.author_name || comment.author_type || "—"} ·{" "}
                                  {formatDateTime(comment.created_at)}
                                </div>
                                <div className="whitespace-pre-wrap">{comment.content ?? ""}</div>
                              </li>
                            ))}
                          </ul>
                        )}
                      </div>
                    ) : null}
                  </div>
                ) : (
                  <EmptyBlock title={t(($) => $.platform.content.noItems)} />
                )
              }
            </QuerySection>
          </TabsContent>

          <TabsContent value="docs">
            <QuerySection
              title={t(($) => $.platform.content.docs)}
              query={docs}
              empty={t(($) => $.platform.content.noItems)}
            >
              {(data) =>
                isNonEmpty(data.items) ? (
                  <div className="flex flex-col gap-4">
                    <ListShell>
                      {data.items.map((doc) => (
                        <ListRow
                          key={doc.id}
                          title={
                            <span className="flex items-center gap-2">
                              <FileText className="size-4" />
                              {doc.title || doc.id}
                            </span>
                          }
                          meta={formatDateTime(doc.updated_at || doc.created_at)}
                          selected={selectedDoc === doc.id}
                          onClick={() => setSelectedDoc(doc.id)}
                        />
                      ))}
                    </ListShell>
                    {docItem ? (
                      <article className="rounded-card border border-border p-3">
                        <h3 className="mb-2 font-heading text-body font-medium">{docItem.title}</h3>
                        <div className="whitespace-pre-wrap text-body text-muted-foreground">
                          {docItem.content ?? "—"}
                        </div>
                      </article>
                    ) : null}
                  </div>
                ) : (
                  <EmptyBlock title={t(($) => $.platform.content.noItems)} />
                )
              }
            </QuerySection>
          </TabsContent>

          <TabsContent value="chats">
            <QuerySection
              title={t(($) => $.platform.content.chatSessions)}
              query={sessions}
              empty={t(($) => $.platform.content.noItems)}
            >
              {(data) =>
                isNonEmpty(data.items) ? (
                  <div className="flex flex-col gap-4">
                    <ListShell>
                      {data.items.map((session) => (
                        <ListRow
                          key={session.id}
                          title={session.title || session.id}
                          meta={formatDateTime(session.updated_at || session.created_at)}
                          selected={selectedSession === session.id}
                          onClick={() => setSelectedSession(session.id)}
                        />
                      ))}
                    </ListShell>
                    {selectedSession ? (
                      <div className="rounded-card border border-border p-3">
                        <div className="mb-2 text-label font-medium">
                          {t(($) => $.platform.content.messages)}
                        </div>
                        {messages.isLoading ? (
                          <LoadingBlock />
                        ) : messages.error ? (
                          <ErrorNotice error={messages.error} onRetry={() => void messages.refetch()} />
                        ) : (
                          <MessageList messages={messages.data?.items ?? []} />
                        )}
                      </div>
                    ) : null}
                  </div>
                ) : (
                  <EmptyBlock title={t(($) => $.platform.content.noItems)} />
                )
              }
            </QuerySection>
          </TabsContent>

          <TabsContent value="agents">
            <QuerySection
              title={t(($) => $.platform.content.agents)}
              query={agents}
              empty={t(($) => $.platform.content.noItems)}
            >
              {(data) =>
                isNonEmpty(data.items) ? (
                  <div className="flex flex-col gap-4">
                    <ListShell>
                      {data.items.map((agent) => (
                        <ListRow
                          key={agent.id}
                          title={agent.name || agent.id}
                          meta={
                            <span className="flex items-center gap-2">
                              <ScopeBadge scope={agent.scope_type} />
                              {agent.model || agent.description}
                            </span>
                          }
                          selected={selectedAgent === agent.id}
                          onClick={() => setSelectedAgent(agent.id)}
                        />
                      ))}
                    </ListShell>
                    {selectedAgent ? (
                      <div className="rounded-card border border-border p-3">
                        <div className="mb-2 text-label font-medium">
                          {t(($) => $.platform.content.runs)}
                        </div>
                        {runs.isLoading ? (
                          <LoadingBlock />
                        ) : runs.error ? (
                          <ErrorNotice error={runs.error} onRetry={() => void runs.refetch()} />
                        ) : (
                          <RunList runs={runs.data?.items ?? []} />
                        )}
                      </div>
                    ) : null}
                  </div>
                ) : (
                  <EmptyBlock title={t(($) => $.platform.content.noItems)} />
                )
              }
            </QuerySection>
          </TabsContent>

          <TabsContent value="autopilots">
            <QuerySection
              title={t(($) => $.platform.content.autopilots)}
              query={autopilots}
              empty={t(($) => $.platform.content.noItems)}
            >
              {(data) =>
                isNonEmpty(data.items) ? (
                  <div className="flex flex-col gap-4">
                    <ListShell>
                      {data.items.map((autopilot) => (
                        <ListRow
                          key={autopilot.id}
                          title={autopilot.title || autopilot.id}
                          meta={
                            <span className="flex items-center gap-2">
                              {autopilot.status ? (
                                <Badge variant="neutral">{autopilot.status}</Badge>
                              ) : null}
                              {autopilot.schedule || autopilot.description}
                            </span>
                          }
                          selected={selectedAutopilot === autopilot.id}
                          onClick={() => setSelectedAutopilot(autopilot.id)}
                        />
                      ))}
                    </ListShell>
                    {selectedAutopilot ? (
                      <div className="rounded-card border border-border p-3">
                        <div className="mb-2 text-label font-medium">
                          {t(($) => $.platform.content.runs)}
                        </div>
                        {autopilotRuns.isLoading ? (
                          <LoadingBlock />
                        ) : autopilotRuns.error ? (
                          <ErrorNotice
                            error={autopilotRuns.error}
                            onRetry={() => void autopilotRuns.refetch()}
                          />
                        ) : (
                          <RunList runs={autopilotRuns.data?.items ?? []} />
                        )}
                      </div>
                    ) : null}
                  </div>
                ) : (
                  <EmptyBlock title={t(($) => $.platform.content.noItems)} />
                )
              }
            </QuerySection>
          </TabsContent>

          <TabsContent value="attachments">
            <QuerySection
              title={t(($) => $.platform.content.attachments)}
              query={attachments}
              empty={t(($) => $.platform.content.noItems)}
            >
              {(data) =>
                isNonEmpty(data.items) ? (
                  <div className="flex flex-col gap-2">
                    {downloadError ? <ErrorNotice error={downloadError} /> : null}
                    <ListShell>
                      {data.items.map((attachment) => (
                        <ListRow
                          key={attachment.id}
                          title={attachment.filename || attachment.id}
                          meta={`${attachment.content_type || "file"} · ${attachment.size} B`}
                          trailing={
                            <Button
                              variant="outline"
                              size="sm"
                              onClick={() => void downloadAttachment(attachment.id, attachment.filename)}
                              disabled={downloading === attachment.id}
                            >
                              {downloading === attachment.id ? <InlineSpinner /> : <Download />}
                              {downloading === attachment.id
                                ? t(($) => $.common.downloading)
                                : t(($) => $.common.download)}
                            </Button>
                          }
                        />
                      ))}
                    </ListShell>
                  </div>
                ) : (
                  <EmptyBlock title={t(($) => $.platform.content.noItems)} />
                )
              }
            </QuerySection>
          </TabsContent>
        </Tabs>
      </PlatformShell>
    </PlatformGate>
  );
}

/** Tenant-scope content agent detail with runs. */
export function PlatformContentAgentPage({
  tenantId,
  agentId,
}: {
  tenantId: string;
  agentId: string;
}) {
  const { t } = useT("tenant");
  const agents = useQuery(platformTenantContentAgentsOptions(tenantId));
  const agent = (agents.data?.items ?? []).find((a) => a.id === agentId);
  const tenantRuns = useQuery({
    queryKey: ["platform", "tenant", tenantId, "content", "agents", agentId, "runs"],
    queryFn: () => platformApi.listTenantContentAgentRuns(tenantId, agentId),
    enabled: !!tenantId && !!agentId,
  });
  const sessions = useQuery(platformTenantAgentSessionsOptions(tenantId, agentId));
  const [selectedSession, setSelectedSession] = React.useState<string | null>(null);
  const messages = useQuery(
    platformTenantAgentMessagesOptions(tenantId, agentId, selectedSession ?? ""),
  );

  return (
    <PlatformGate>
      <PlatformShell>
        <PageHeader
          back={
            <AppLink
              href={paths.platformContent(tenantId)}
              className="inline-flex items-center gap-1 hover:underline"
            >
              <ArrowLeft className="size-3.5" />
              {t(($) => $.platform.content.title)}
            </AppLink>
          }
          title={agent?.name || agentId}
          subtitle={agent?.description ?? undefined}
        />
        <ReadOnlyBanner />
        {agent ? (
          <div className="flex flex-wrap items-center gap-2 text-body">
            <ScopeBadge scope={agent.scope_type} />
            <Badge variant="neutral">{agent.lifecycle_status || "active"}</Badge>
            {agent.model ? <span className="text-muted-foreground">{agent.model}</span> : null}
          </div>
        ) : null}
        <QuerySection
          title={t(($) => $.platform.content.runs)}
          query={tenantRuns}
          empty={t(($) => $.platform.content.noItems)}
        >
          {(data) =>
            data.items.length === 0 ? (
              <EmptyBlock title={t(($) => $.platform.content.noItems)} />
            ) : (
              <RunList runs={data.items} />
            )
          }
        </QuerySection>
        <QuerySection
          title={t(($) => $.platform.content.sessions)}
          query={sessions}
          empty={t(($) => $.platform.content.noItems)}
        >
          {(data) =>
            data.items.length === 0 ? (
              <EmptyBlock title={t(($) => $.platform.content.noItems)} />
            ) : (
              <div className="flex flex-col gap-4">
                <ListShell>
                  {data.items.map((session) => (
                    <ListRow
                      key={session.id}
                      title={session.title || session.id}
                      meta={formatDateTime(session.updated_at || session.created_at)}
                      selected={selectedSession === session.id}
                      onClick={() => setSelectedSession(session.id)}
                    />
                  ))}
                </ListShell>
                {selectedSession ? (
                  <div className="rounded-card border border-border p-3">
                    <div className="mb-2 text-label font-medium">
                      {t(($) => $.platform.content.messages)}
                    </div>
                    {messages.isLoading ? (
                      <LoadingBlock />
                    ) : messages.error ? (
                      <ErrorNotice error={messages.error} onRetry={() => void messages.refetch()} />
                    ) : (
                      <MessageList messages={messages.data?.items ?? []} />
                    )}
                  </div>
                ) : null}
              </div>
            )
          }
        </QuerySection>
      </PlatformShell>
    </PlatformGate>
  );
}

/** Personal agent read-only content: sessions/messages and runs. */
export function PlatformContentPersonalAgentPage({
  tenantId,
  agentId,
}: {
  tenantId: string;
  agentId: string;
}) {
  const { t } = useT("tenant");
  const agents = useQuery(platformPersonalAgentsOptions(tenantId));
  const agent = (agents.data?.items ?? []).find((a) => a.id === agentId);
  const sessions = useQuery(platformPersonalAgentSessionsOptions(tenantId, agentId));
  const runs = useQuery(platformPersonalAgentRunsOptions(tenantId, agentId));
  const [selectedSession, setSelectedSession] = React.useState<string | null>(null);
  const messages = useQuery(
    platformPersonalAgentMessagesOptions(tenantId, agentId, selectedSession ?? ""),
  );

  return (
    <PlatformGate>
      <PlatformShell>
        <PageHeader
          back={
            <AppLink
              href={paths.platformContent(tenantId)}
              className="inline-flex items-center gap-1 hover:underline"
            >
              <ArrowLeft className="size-3.5" />
              {t(($) => $.platform.content.title)}
            </AppLink>
          }
          title={agent?.name || agentId}
          subtitle={agent?.description ?? undefined}
        />
        <ReadOnlyBanner />
        <QuerySection
          title={t(($) => $.platform.content.sessions)}
          query={sessions}
          empty={t(($) => $.platform.content.noItems)}
        >
          {(data) =>
            data.items.length === 0 ? (
              <EmptyBlock title={t(($) => $.platform.content.noItems)} />
            ) : (
              <div className="flex flex-col gap-4">
                <ListShell>
                  {data.items.map((session) => (
                    <ListRow
                      key={session.id}
                      title={session.title || session.id}
                      meta={formatDateTime(session.updated_at || session.created_at)}
                      selected={selectedSession === session.id}
                      onClick={() => setSelectedSession(session.id)}
                    />
                  ))}
                </ListShell>
                {selectedSession ? (
                  <div className="rounded-card border border-border p-3">
                    <div className="mb-2 text-label font-medium">
                      {t(($) => $.platform.content.messages)}
                    </div>
                    {messages.isLoading ? (
                      <LoadingBlock />
                    ) : messages.error ? (
                      <ErrorNotice error={messages.error} onRetry={() => void messages.refetch()} />
                    ) : (
                      <MessageList messages={messages.data?.items ?? []} />
                    )}
                  </div>
                ) : null}
              </div>
            )
          }
        </QuerySection>
        <QuerySection
          title={t(($) => $.platform.content.runs)}
          query={runs}
          empty={t(($) => $.platform.content.noItems)}
        >
          {(data) =>
            data.items.length === 0 ? (
              <EmptyBlock title={t(($) => $.platform.content.noItems)} />
            ) : (
              <RunList runs={data.items} />
            )
          }
        </QuerySection>
      </PlatformShell>
    </PlatformGate>
  );
}
