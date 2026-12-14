<script lang="ts">
function reload(): void {
	window.location.reload();
}
</script>

<main>
	<strong role="alert">Unable to display this page. Reload to try again.</strong>
	<button type="button" onclick={reload}>Reload</button>
</main>

<style>
	main {
		display: flex;
		align-items: center;
		justify-content: center;
		gap: var(--space-3);
		padding: var(--space-5);
	}

	strong {
		color: var(--failed-text);
		font-family: var(--face-title);
		font-size: var(--size-label);
		font-weight: var(--weight-strong);
		line-height: var(--leading-tight);
	}
</style>
