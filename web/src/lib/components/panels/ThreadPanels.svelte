
<script lang="ts">
import type { PanelKind } from "#lib/commands.ts";
import AdvisorPanel from "#lib/components/panels/AdvisorPanel.svelte";
import BtwDrawer from "#lib/components/panels/BtwDrawer.svelte";
import BugPanel from "#lib/components/panels/BugPanel.svelte";
import CompactPanel from "#lib/components/panels/CompactPanel.svelte";
import CopyPanel from "#lib/components/panels/CopyPanel.svelte";
import FlowPanel from "#lib/components/panels/FlowPanel.svelte";
import ForkPanel from "#lib/components/panels/ForkPanel.svelte";
import HandoffPanel from "#lib/components/panels/HandoffPanel.svelte";
import KeywordsPanel from "#lib/components/panels/KeywordsPanel.svelte";
import MailPanel from "#lib/components/panels/MailPanel.svelte";
import McpPanel from "#lib/components/panels/McpPanel.svelte";
import NewThreadPanel from "#lib/components/panels/NewThreadPanel.svelte";
import PresetPanel from "#lib/components/panels/PresetPanel.svelte";
import ResumePanel from "#lib/components/panels/ResumePanel.svelte";
import ReviewStartPanel from "#lib/components/panels/ReviewStartPanel.svelte";
import RewindPanel from "#lib/components/panels/RewindPanel.svelte";
import TopologyViewer from "#lib/components/panels/TopologyViewer.svelte";
import TreePanel from "#lib/components/panels/TreePanel.svelte";
import UndoFilesPanel from "#lib/components/panels/UndoFilesPanel.svelte";
import UsagePanel from "#lib/components/panels/UsagePanel.svelte";
import type { Session } from "#lib/session.svelte.ts";

interface Props {
	readonly session: Session;
}

let { session }: Props = $props();

function isMounted(kind: PanelKind): boolean {
	return session.panel === kind || session.openedPanels[kind] === true;
}
</script>

<ResumePanel {session} open={session.panel === "resume"} />
<NewThreadPanel {session} open={session.panel === "new"} />
<CompactPanel {session} open={session.panel === "compact"} />
<ForkPanel {session} open={session.panel === "fork"} />
<TreePanel {session} open={session.panel === "tree"} />
<RewindPanel {session} open={session.panel === "rewind"} />
<AdvisorPanel {session} open={session.panel === "advisor"} />
<MailPanel {session} open={session.panel === "mail"} />
<ReviewStartPanel {session} open={session.panel === "review"} />
{#if isMounted("preset")}
	<PresetPanel {session} open={session.panel === "preset"} />
{/if}
{#if isMounted("usage")}
	<UsagePanel {session} open={session.panel === "usage"} />
{/if}
{#if isMounted("flow")}
	<FlowPanel {session} open={session.panel === "flow"} />
{/if}
{#if isMounted("agents")}
	<TopologyViewer {session} open={session.panel === "agents"} />
{/if}
{#if isMounted("btw")}
	<BtwDrawer {session} open={session.panel === "btw"} />
{/if}
{#if isMounted("undo-files")}
	<UndoFilesPanel {session} open={session.panel === "undo-files"} />
{/if}
{#if isMounted("bug")}
	<BugPanel {session} open={session.panel === "bug"} />
{/if}
{#if isMounted("handoff")}
	<HandoffPanel {session} open={session.panel === "handoff"} />
{/if}
{#if isMounted("copy")}
	<CopyPanel {session} open={session.panel === "copy"} />
{/if}
{#if isMounted("mcp")}
	<McpPanel {session} open={session.panel === "mcp"} />
{/if}
{#if isMounted("keywords")}
	<KeywordsPanel {session} open={session.panel === "keywords"} />
{/if}
