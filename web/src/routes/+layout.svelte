<script lang="ts">
import "../app.css";
import "#lib/theme/fonts.css";
import {
	applyTheme,
	installTokens,
	parseThemeSetting,
	themeStorageKey,
} from "#lib/theme/theme.ts";
import ErrorPage from "./+error.svelte";

installTokens(document);
applyTheme(
	parseThemeSetting(localStorage.getItem(themeStorageKey)),
	document,
	localStorage,
);

let { children } = $props();
</script>

<svelte:window
	onkeydowncapture={() =>
		document.documentElement.toggleAttribute("data-keyboard", true)}
	onpointerdowncapture={() =>
		document.documentElement.toggleAttribute("data-keyboard", false)}
/>

<svelte:boundary>
	{@render children()}
	{#snippet failed()}
		<ErrorPage />
	{/snippet}
</svelte:boundary>
