const lineStep = 48;

function pageStep(body: HTMLElement): number {
	return Math.max(lineStep, body.clientHeight - lineStep);
}

const scrolls: Readonly<Record<string, (body: HTMLElement) => void>> = {
	ArrowUp: (body) => body.scrollBy({ top: -lineStep, behavior: "auto" }),
	ArrowDown: (body) => body.scrollBy({ top: lineStep, behavior: "auto" }),
	PageUp: (body) => body.scrollBy({ top: -pageStep(body), behavior: "auto" }),
	PageDown: (body) => body.scrollBy({ top: pageStep(body), behavior: "auto" }),
	Home: (body) => body.scrollTo({ top: 0, behavior: "auto" }),
	End: (body) => body.scrollTo({ top: body.scrollHeight, behavior: "auto" }),
};

export function scrollDetails(
	event: KeyboardEvent,
	target: Node,
	details: HTMLElement | undefined,
): void {
	const scroll = scrolls[event.key];
	if (scroll === undefined || details === undefined) return;
	if (event.defaultPrevented || event.ctrlKey || event.metaKey || event.altKey)
		return;
	if (details.contains(target) || details.scrollHeight <= details.clientHeight)
		return;
	event.preventDefault();
	scroll(details);
}
