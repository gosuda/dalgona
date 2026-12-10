(() => {
	const failures = [];
	const coarse = matchMedia("(pointer: coarse)").matches;
	const root = getComputedStyle(document.documentElement);
	const control =
		Number.parseFloat(root.getPropertyValue("--control-height")) || 36;
	const coarseControl =
		Number.parseFloat(root.getPropertyValue("--control-height-coarse")) || 44;
	const targetMin =
		Number.parseFloat(root.getPropertyValue("--target-min")) || 24;
	const minWidth = coarse ? coarseControl : targetMin;
	const minHeight = coarse ? coarseControl : targetMin;
	const selector = "button, a[href], input, select, summary, [role=option]";
	const measureBox = (el) => {
		if (
			el.tagName === "INPUT" &&
			(el.type === "radio" || el.type === "checkbox")
		) {
			const label = el.closest("label") ?? el.labels?.[0] ?? null;
			if (label) return label.getBoundingClientRect();
		}
		return el.getBoundingClientRect();
	};
	for (const el of document.querySelectorAll(selector)) {
		if (el.classList.contains("skip-link") && document.activeElement !== el) {
			continue;
		}
		const rawBox = el.getBoundingClientRect();
		if (rawBox.width === 0 || rawBox.height === 0) continue;
		const box = measureBox(el);
		if (box.width === 0 || box.height === 0) continue;
		const text = (el.closest("label")?.textContent ?? el.textContent ?? "")
			.trim()
			.slice(0, 30);
		const label = `${el.tagName.toLowerCase()}${text ? ` "${text}"` : ""}`;
		const size = `${Math.round(box.width)}x${Math.round(box.height)}`;
		if (box.width < minWidth - 0.5 || box.height < minHeight - 0.5) {
			failures.push(`${label}: ${size}px (want >= ${minWidth}x${minHeight})`);
			continue;
		}
		const isControl = el.tagName === "BUTTON" || el.tagName === "SELECT";
		if (!coarse && isControl && box.height < control - 0.5) {
			failures.push(`${label}: ${size}px tall (want >= ${control}px)`);
		}
	}
	return { ok: failures.length === 0, failures: failures.slice(0, 50) };
})();
