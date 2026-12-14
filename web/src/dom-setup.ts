const nodeNames: Readonly<Record<number, string>> = {
	3: "#text",
	8: "#comment",
	9: "#document",
	11: "#document-fragment",
};

document.execCommand = () => false;

const openPopovers = new WeakSet<HTMLElement>();

HTMLElement.prototype.showPopover = function () {
	openPopovers.add(this);
	this.hidden = false;
};

HTMLElement.prototype.hidePopover = function () {
	openPopovers.delete(this);
	this.hidden = true;
};

HTMLElement.prototype.togglePopover = function (options) {
	const force = typeof options === "boolean" ? options : options?.force;
	const open = force ?? !openPopovers.has(this);
	if (open) this.showPopover();
	else this.hidePopover();
	return open;
};

Object.defineProperty(Node.prototype, "nodeName", {
	configurable: true,
	get(this: Node) {
		if (this.nodeType === Node.ELEMENT_NODE) return (this as Element).tagName;
		return nodeNames[this.nodeType] ?? "";
	},
});
