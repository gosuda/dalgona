(() => {
	const failures = [];
	const fields = [...document.querySelectorAll("input, textarea, select")];
	if (fields.length === 0)
		return { ok: false, failures: ["fields: none found"] };
	for (const field of fields) {
		const size = Number.parseFloat(getComputedStyle(field).fontSize);
		if (size < 16) {
			const label =
				field.id ||
				field.getAttribute("aria-label") ||
				field.name ||
				field.tagName.toLowerCase();
			failures.push(`${label}: font-size ${size}px (want >= 16px)`);
		}
	}
	function luminance(color) {
		const [r, g, b] = color.match(/[\d.]+/g).map((channel) => {
			const value = Number(channel) / 255;
			return value <= 0.04045
				? value / 12.92
				: ((value + 0.055) / 1.055) ** 2.4;
		});
		return 0.2126 * r + 0.7152 * g + 0.0722 * b;
	}
	const hints = document.querySelectorAll(
		"input[placeholder], textarea[placeholder]",
	);
	if (hints.length === 0) failures.push("placeholders: none found");
	for (const field of hints) {
		let ground = field;
		while (getComputedStyle(ground).backgroundColor === "rgba(0, 0, 0, 0)") {
			ground = ground.parentElement;
		}
		const hint = getComputedStyle(field, "::placeholder");
		const ink = luminance(hint.color);
		const background = luminance(getComputedStyle(ground).backgroundColor);
		const ratio =
			(Math.max(ink, background) + 0.05) / (Math.min(ink, background) + 0.05);
		if (
			!(ratio >= 4.5) ||
			hint.opacity !== "1" ||
			hint.color.startsWith("rgba(")
		) {
			failures.push(
				`${field.placeholder}: ${hint.color} at opacity ${hint.opacity}, contrast ${ratio.toFixed(3)}:1 (want opaque text at 4.5:1 or higher)`,
			);
		}
	}
	return { ok: failures.length === 0, failures };
})();
