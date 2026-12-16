<script lang="ts">
import { questionRemainingMs } from "#lib/question.ts";
import type { StructuredQuestionRequest } from "#lib/types.ts";

let {
	request,
	remaining = $bindable(0),
}: { request: StructuredQuestionRequest; remaining?: number } = $props();
const seconds = $derived(Math.ceil(remaining / 1000));

$effect(() => {
	let timer: ReturnType<typeof setTimeout> | undefined;
	function refresh(): void {
		const ms = questionRemainingMs(request);
		remaining = ms;
		if (ms > 0) timer = setTimeout(refresh, Math.ceil(ms % 1000 || 1000));
	}
	refresh();
	return () => clearTimeout(timer);
});
</script>

<span role="timer">{Math.floor(seconds / 60)}:{String(seconds % 60).padStart(2, "0")} left</span>

<style>
	span {
		white-space: nowrap;
		font-variant-numeric: tabular-nums;
	}
</style>
