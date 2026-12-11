<script lang="ts">
import DiagramViewer from "#lib/components/DiagramViewer.svelte";
import { renderDiagram } from "#lib/diagrams.ts";
import { createStreamingMarkdown } from "#lib/markdown.ts";

interface Props {
	readonly text: string;
	readonly streaming: boolean;
}

interface InspectableDiagram {
	readonly lang: string;
	readonly svg: string;
	readonly origin: string;
}

let { text, streaming }: Props = $props();
const streamRenderer = createStreamingMarkdown();
let frameHtml = $state<string | null>(null);
let latest = "";
let frame = 0;
let host: HTMLDivElement | null = $state(null);
let inspecting = $state<InspectableDiagram | null>(null);
const html = $derived(
	streaming
		? (frameHtml ?? streamRenderer.render(text, true))
		: streamRenderer.render(text, false),
);

function originForElement(element: Element): string {
	const rect = element.getBoundingClientRect();
	if (rect.width <= 0 && rect.height <= 0) {
		return "center";
	}
	const cx = Math.round(rect.left + rect.width / 2);
	const cy = Math.round(rect.top + rect.height / 2);
	return `${cx}px ${cy}px`;
}

$effect(() => {
	latest = text;
	if (!streaming) {
		frameHtml = null;
		return;
	}
	if (frame !== 0) return;
	frame = requestAnimationFrame(() => {
		frame = 0;
		frameHtml = streamRenderer.render(latest, true);
	});
});

$effect(() => () => {
	cancelAnimationFrame(frame);
	frame = 0;
});

$effect(() => {
	void html;
	const root = host;
	if (!root) return;
	let cancelled = false;
	for (const block of root.querySelectorAll<HTMLElement>(
		"pre.diagram[class*=language-]:not(.diagram-pending)",
	)) {
		const lang = block.className.match(/language-([a-z0-9+#-]+)/i)?.[1] ?? "";
		const source = block.textContent ?? "";
		renderDiagram(lang, source)
			.then((svg) => {
				if (cancelled || !block.isConnected) return;
				const figure = document.createElement("div");
				figure.className = "diagram diagram-rendered";
				figure.innerHTML = svg;
				const toolbar = document.createElement("div");
				toolbar.className = "diagram-bar";
				const button = document.createElement("button");
				button.type = "button";
				button.className = "quiet";
				button.textContent = "Inspect diagram";
				button.addEventListener("click", () => {
					inspecting = { lang, svg, origin: originForElement(button) };
				});
				toolbar.append(button);
				figure.append(toolbar);
				figure.addEventListener("click", (event) => {
					if (
						event.target instanceof HTMLElement &&
						event.target.closest("button")
					) {
						return;
					}
					if (window.getSelection()?.toString() !== "") return;
					inspecting = { lang, svg, origin: originForElement(figure) };
				});
				block.replaceWith(figure);
			})
			.catch((error: unknown) => {
				if (cancelled || !block.isConnected) return;
				block.classList.add("diagram-error");
				block.title = `diagram render failed: ${String(error instanceof Error ? error.message : error)}`;
			});
	}
	return () => {
		cancelled = true;
	};
});
</script>

<div class="markdown" bind:this={host}>{@html html}</div>{#if inspecting !== null}<DiagramViewer
		open
		svg={inspecting.svg}
		label={inspecting.lang}
		origin={inspecting.origin}
		onClose={() => (inspecting = null)}
	/>{/if}
