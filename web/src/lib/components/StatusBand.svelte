<script lang="ts">
import {
	approvalGlyphs,
	contextFraction,
	effortGlyph,
	folderGlyph,
	moonGlyph,
	queueGlyph,
} from "#lib/band.ts";
import Mark from "#lib/components/Mark.svelte";
import { countLabel } from "#lib/labels.ts";
import type { CandyStatus } from "#lib/reducer.ts";
import { effortView, isAutoView, pickableLevels } from "#lib/session/effort.ts";
import type {
	EffortPick,
	ModelOption,
	StatusInfo,
	TokenUsage,
} from "#lib/types.ts";

interface Props {
	status: StatusInfo;
	threadTitle?: string;
	effortPick?: EffortPick | null;
	models: readonly ModelOption[];
	selectedModel: string;
	modelDisabled: boolean;
	usage: TokenUsage | null;
	statusHide: readonly string[];
	folder: string;
	queued: number;
	candy?: CandyStatus;
	onOpenModel: () => void;
}

let {
	status,
	threadTitle,
	effortPick = null,
	models,
	selectedModel,
	modelDisabled,
	usage,
	statusHide,
	folder,
	queued,
	candy = { state: "intact", label: "Ready" },
	onOpenModel,
}: Props = $props();

const hidden = $derived(new Set(statusHide));
const model = $derived(models.find((entry) => entry.id === status.model));
const levels = $derived(pickableLevels(model?.efforts ?? []));
const supplied = $derived(model?.efforts ?? []);
const view = $derived(
	effortView(status.effort ?? model?.defaultEffort ?? null, effortPick),
);
const effort = $derived(view?.label ?? null);
const rank = $derived(view?.level == null ? -1 : levels.indexOf(view.level));
const autoText = $derived(view !== null && isAutoView(view));
const fraction = $derived(usage === null ? null : contextFraction(usage));
const percent = $derived(fraction === null ? 0 : Math.round(fraction * 100));
const sandboxGlyph = $derived(
	status.sandbox === "read-only"
		? "\u{F0341}"
		: status.sandbox === "workspace-write"
			? "\u{F03D7}"
			: "\u{F002A}",
);
const sandboxAriaLabel = $derived.by(() => {
	const fb = status.sandboxFallback;
	if (!fb) return `Sandbox ${status.sandbox}`;
	const detail =
		fb.cause && fb.choice
			? `${fb.cause} (${fb.choice})`
			: fb.cause || fb.choice || "";
	return detail === ""
		? `Sandbox ${status.sandbox}`
		: `Sandbox ${status.sandbox} · fallback: ${detail}`;
});
const queueLabel = $derived(
	`${countLabel(queued, "follow-up", "follow-ups")} queued`,
);
const shown = $derived({
	effort:
		supplied.length >= 2 && (rank >= 0 || autoText) && !hidden.has("effort"),
	approval: !hidden.has("approval"),
	sandbox: !hidden.has("sandbox"),
	folder: folder !== "" && !hidden.has("folder"),
	queue: queued > 0 && !hidden.has("queue"),
	context: fraction !== null && !hidden.has("context"),
	mark: !hidden.has("mark"),
});
const secondRow = $derived(
	shown.effort ||
		shown.approval ||
		shown.sandbox ||
		shown.folder ||
		shown.queue,
);
const thirdRow = $derived(shown.context || shown.mark);
</script>

<div class="status-band">
	<div class="band">
		<dl class="row">
			<div class="item model" data-item="model">
				<dt class="sr-only">Model</dt>
				<dd>
					<button
						type="button"
						class="model-button"
						disabled={modelDisabled}
						onclick={() => onOpenModel()}
					>
						{selectedModel === "" ? "Choose a model" : selectedModel}
					</button>
				</dd>
			</div>
		</dl>
		{#if secondRow}
			<dl class="row">
				{#if shown.effort}
					<div class="item" data-item="effort">
						<dt class="sr-only">Effort</dt>
						<dd>
							{#if rank >= 0}
								<span class="glyph" role="img" aria-label="Effort {effort}"
									>{effortGlyph(rank, levels.length)}</span
								>
							{/if}
							{#if autoText}
								<span class="effort-auto">{effort}</span>
							{/if}
						</dd>
					</div>
				{/if}
				{#if shown.approval}
					<div class="item" data-item="approval">
						<dt class="sr-only">Approval</dt>
						<dd>
							<span class="glyph" role="img" aria-label="Approval {status.approval}"
								>{approvalGlyphs[status.approval] ?? status.approval}</span
							>
						</dd>
					</div>
				{/if}
				{#if shown.sandbox}
					<div class="item" data-item="sandbox">
						<dt class="sr-only">Sandbox</dt>
						<dd>
							<span class="glyph" role="img" aria-label={sandboxAriaLabel}
								>{sandboxGlyph}</span
							>
						</dd>
					</div>
				{/if}
				{#if shown.folder}
					<div class="item" data-item="folder">
						<dt class="sr-only">Folder</dt>
						<dd>
							<span class="glyph" role="img" aria-label={folder} title={folder}
								>{folderGlyph}</span
							>
						</dd>
					</div>
				{/if}
				{#if shown.queue}
					<div class="item" data-item="queue">
						<dt class="sr-only">Queue</dt>
						<dd>
							<span class="glyph" role="img" aria-label={queueLabel}>{queueGlyph}</span>
							<span class="count" aria-hidden="true">{queued}</span>
						</dd>
					</div>
				{/if}
			</dl>
		{/if}
		{#if thirdRow}
			<dl class="row">
				{#if shown.context && fraction !== null}
					<div class="item" data-item="context">
						<dt class="sr-only">Context</dt>
						<dd class="gauge">
							<span class="glyph" role="img" aria-label="Context {percent}% used"
								>{moonGlyph(fraction)}</span
							>
							<span class="percent">{percent}%</span>
						</dd>
					</div>
				{/if}
				{#if shown.mark}
					<div class="item mark-item" data-item="mark" data-candy-state={candy.state}>
						<dt class="sr-only">Mark</dt>
						<dd>
							<span
								class="candy-word"
								class:strained={candy.state === "hairline-crack"}
								class:verified={candy.state === "stamped-clean"}
							>{candy.label}</span>
							<Mark size={24} state={candy.state} />
						</dd>
					</div>
				{/if}
			</dl>
		{/if}
	</div>
	<p
		class="candy-banner"
		data-candy-state={candy.state}
		class:visible={!shown.mark}
		class:strained={candy.state === "hairline-crack"}
		class:verified={candy.state === "stamped-clean"}
	>{candy.label}</p>
	<details class="band-more">
		<summary>Status</summary>
		<ul>
			{#if threadTitle}<li>thread {threadTitle}</li>{/if}
			<li>model {selectedModel || "Choose a model"}</li>
			{#if shown.effort}<li>effort {effort}</li>{/if}
			{#if shown.approval}<li>approval {status.approval}</li>{/if}
			{#if shown.sandbox}<li>sandbox {status.sandbox}</li>{/if}
			{#if shown.folder}<li>folder {folder}</li>{/if}
			{#if shown.queue}<li>{queueLabel}</li>{/if}
			{#if shown.context}<li>context {percent}% used</li>{/if}
			{#if shown.mark}<li>mark dalgona · {candy.label}</li>{/if}
		</ul>
	</details>
</div>

<style>
	.sr-only {
		position: absolute;
		width: 1px;
		height: 1px;
		overflow: hidden;
		clip: rect(0 0 0 0);
		white-space: nowrap;
	}

	.status-band {
		display: grid;
		grid-template-columns: minmax(0, 1fr) auto;
		align-items: center;
		justify-items: end;
		flex: 0 1 auto;
		min-width: 8rem;
		gap: var(--space-1);
		margin-inline-start: auto;
	}

	.band {
		display: flex;
		flex-direction: column;
		align-items: flex-end;
		width: 100%;
		min-width: 0;
		overflow: hidden;
		padding: 2px var(--space-1);
		gap: 2px;
		margin: 0;
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	.row {
		display: flex;
		align-items: center;
		justify-content: flex-end;
		gap: var(--space-3);
		min-width: 0;
		max-width: 100%;
		margin: 0;
	}

	.item {
		display: flex;
		align-items: center;
		gap: var(--space-1);
	}

	.item.model, [data-item="effort"] {
		min-width: 0;
	}

	.item dd {
		display: flex;
		align-items: center;
		gap: var(--space-1);
		margin: 0;
		min-width: 0;
	}

	.item :global(.mark) {
		margin: 0;
	}

	.candy-word,
	.candy-banner {
		color: var(--dim);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
		white-space: nowrap;
	}

	.candy-word.strained,
	.candy-banner.strained {
		color: var(--warning-text);
		font-weight: var(--weight-title);
	}

	.candy-word.verified,
	.candy-banner.verified {
		color: var(--added-text);
		font-weight: var(--weight-title);
	}

	.candy-banner {
		display: none;
		margin: 0;
	}

	.candy-banner.visible {
		display: block;
	}

	.item.model .model-button {
		max-width: 20rem;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	@media (pointer: coarse) {
		.item.model .model-button {
			min-width: var(--control-height-coarse);
		}
	}

	.glyph {
		font-family: "Symbols Nerd Subset", sans-serif;
		font-size: var(--size-small);
		line-height: var(--leading-tight);
	}

	[data-item="effort"] {
		width: 8rem;
		max-width: 100%;
		justify-content: flex-end;
	}

	.effort-auto {
		font-size: var(--size-small);
		line-height: var(--leading-tight);
	}

	.gauge .percent {
		font-weight: var(--weight-strong);
	}

	.band-more {
		font-size: var(--size-caption);
	}

	.band-more summary {
		cursor: pointer;
		align-content: center;
		min-height: var(--control-height-coarse);
	}

	.band-more[open] {
		grid-column: 1 / -1;
		justify-self: stretch;
		overflow-wrap: anywhere;
	}

	.band-more ul {
		margin: var(--space-1) 0 0;
		padding-inline-start: var(--space-4);
		max-height: 30dvh;
		overflow-y: auto;
		overscroll-behavior: contain;
	}

	@media (max-width: 40rem) {
		.status-band {
			justify-items: stretch;
			flex-basis: 100%;
			margin-inline-start: 0;
			width: 100%;
			max-width: 100%;
			container: band / inline-size;
		}

		.band {
			display: grid;
			grid-auto-flow: column;
			grid-auto-columns: minmax(0, max-content);
			grid-template-columns: minmax(0, 1fr);
			justify-content: end;
			align-items: stretch;
			gap: var(--space-1) var(--space-3);
		}

		.row {
			display: contents;
		}

		.item.model .model-button {
			max-width: 100%;
		}

		[data-item="effort"] {
			width: 4rem;
		}

		.effort-auto {
			white-space: normal;
			overflow-wrap: anywhere;
		}

		.candy-word {
			white-space: normal;
			overflow-wrap: anywhere;
		}

		@container band (max-width: 30rem) {
			[data-item="folder"] {
				display: none;
			}
		}

		@container band (max-width: 26rem) {
			.band {
				column-gap: var(--space-1);
			}

			[data-item="queue"] {
				display: none;
			}
		}

		@container band (max-width: 16rem) {
			[data-item="effort"] {
				display: none;
			}
		}

		@container band (max-width: 12rem) {
			[data-item="mark"] {
				display: none;
			}
		}
	}
</style>
