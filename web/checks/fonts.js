(async () => {
	const failures = [];
	const text = document.createElement("span");
	text.style.fontFamily = "var(--face-text)";
	text.textContent = "Aa 한글";
	const title = document.createElement("span");
	title.style.fontFamily = "var(--face-title)";
	title.textContent = "Aa";
	document.body.append(text, title);
	text.getBoundingClientRect();
	title.getBoundingClientRect();
	await document.fonts.ready;
	const samples = [
		["Hanken Grotesk Variable", "Aa"],
		["Bricolage Grotesque Variable", "Aa"],
		["Pretendard Variable", "한글"],
		["Symbols Nerd Subset", "\u{F0873}"],
	];
	for (const [family, sample] of samples)
		await document.fonts
			.load(`16px "${family}"`, sample)
			.catch((error) => failures.push(`${family}: ${error.message}`));
	await document.fonts.ready;
	const firstFamily = (el) =>
		getComputedStyle(el)
			.fontFamily.split(",")[0]
			.trim()
			.replaceAll(/^["']+|["']+$/g, "");
	const used = [
		["text probe", text, "Hanken Grotesk Variable"],
		["title probe", title, "Bricolage Grotesque Variable"],
	];
	const heading = document.querySelector("h1, h2, h3");
	if (heading !== null)
		used.push(["heading", heading, "Bricolage Grotesque Variable"]);
	used.push(["body", document.body, "Hanken Grotesk Variable"]);
	const code = document.querySelector("code, pre, .command");
	if (code !== null) used.push(["code", code, "ui-monospace"]);
	for (const glyph of document.querySelectorAll(".glyph"))
		used.push([
			`glyph ${glyph.getAttribute("aria-label") ?? ""}`,
			glyph,
			"Symbols Nerd Subset",
		]);
	for (const [label, el, family] of used) {
		const computed = getComputedStyle(el).fontFamily;
		const first = firstFamily(el);
		if (first !== family)
			failures.push(
				`${label}: font-family ${computed} starts with ${first} (want ${family})`,
			);
	}
	const markdown = document.createElement("div");
	markdown.className = "markdown";
	document.body.append(markdown);
	markdown.style.width = "16ch";
	const bodySize = Number.parseFloat(getComputedStyle(document.body).fontSize);
	for (const level of ["h3", "h4", "h5", "h6"]) {
		const headingProbe = document.createElement(level);
		headingProbe.textContent = "한글 English";
		markdown.append(headingProbe);
		if (Number.parseFloat(getComputedStyle(headingProbe).fontSize) < bodySize)
			failures.push(`Markdown ${level} smaller than body text`);
	}
	markdown.append(`한글 English /${"a".repeat(100)}`);
	if (
		markdown.scrollWidth > markdown.clientWidth ||
		getComputedStyle(markdown).wordBreak !== "keep-all"
	)
		failures.push("Markdown outside a message breaks words or overflows");
	markdown.remove();
	for (const name of ["files-trigger", "jump"]) {
		const counter = document.createElement("button");
		counter.className = name;
		document.body.append(counter);
		counter.textContent = "1111";
		const width = counter.getBoundingClientRect().width;
		counter.textContent = "8888";
		if (counter.getBoundingClientRect().width !== width)
			failures.push(`${name}: changing digits moves the button`);
		counter.remove();
	}
	text.remove();
	title.remove();

	const loaded = (family) =>
		[...document.fonts].filter(
			(face) =>
				face.family.replaceAll('"', "") === family && face.status === "loaded",
		);
	for (const [family] of samples) {
		if (loaded(family).length === 0)
			failures.push(`${family}: no face is loaded`);
	}

	const hangul = [0xac00, 0xd7a3];
	const coversHangul = (range) =>
		range.split(",").some((part) => {
			const [start, end = start] = part
				.trim()
				.replace(/^U\+/i, "")
				.split("-")
				.map((hex) => Number.parseInt(hex, 16));
			return start <= hangul[1] && end >= hangul[0];
		});
	for (const face of loaded("Pretendard Variable")) {
		if (!coversHangul(face.unicodeRange))
			failures.push(
				`Pretendard Variable face covers no Hangul: ${face.unicodeRange}`,
			);
	}
	return { ok: failures.length === 0, failures };
})();
