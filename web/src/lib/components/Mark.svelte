<script lang="ts">
import hairlineCrackSvg from "#lib/assets/candy/hairline-crack.svg?inline";
import intactSvg from "#lib/assets/candy/intact.svg?inline";
import stampedCleanSvg from "#lib/assets/candy/stamped-clean.svg?inline";
import type { CandyState } from "#lib/reducer.ts";

interface Props {
	readonly size?: number;
	readonly state?: CandyState;
}

const candySources: Readonly<Record<CandyState, string>> = {
	intact: intactSvg,
	"hairline-crack": hairlineCrackSvg,
	"stamped-clean": stampedCleanSvg,
};

const candyAlts: Readonly<Record<CandyState, string>> = {
	intact:
		"dalgona: a caramel candy stamped with a crescent moon and the rabbit Gona",
	"hairline-crack":
		"dalgona: a caramel candy with a hairline crack stamped with a crescent moon and the rabbit Gona",
	"stamped-clean":
		"dalgona: a cleanly stamped caramel candy with a crescent moon and the rabbit Gona",
};

let { size = 48, state = "intact" }: Props = $props();
const effectiveSize = $derived(Math.max(24, size));
const source = $derived(candySources[state]);
const alt = $derived(candyAlts[state]);
</script>

<img
	class="mark"
	src={source}
	{alt}
	data-candy-state={state}
	width={effectiveSize}
	height={effectiveSize}
/>

<style>
	.mark {
		display: block;
		flex: none;
		margin-block-end: var(--space-3);
	}
</style>
