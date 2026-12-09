import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import ChangedFilesDrawer from "#lib/components/ChangedFilesDrawer.svelte";
import type { ChangedFileEntry } from "#lib/transcript.ts";

function stubNarrowSheet(matches: boolean): () => void {
	const original = window.matchMedia;
	window.matchMedia = vi.fn((query: string) => ({
		matches: query === "(max-width: 60rem)" ? matches : false,
		media: query,
		onchange: null,
		addEventListener: vi.fn(),
		removeEventListener: vi.fn(),
		addListener: vi.fn(),
		removeListener: vi.fn(),
		dispatchEvent: vi.fn(),
	})) as unknown as typeof window.matchMedia;
	return () => {
		window.matchMedia = original;
	};
}

const sampleFiles: readonly ChangedFileEntry[] = [
	{
		path: "web/src/app.css",
		itemId: "fc-1",
		turnId: "turn-1",
		editCount: 2,
		change: {
			path: "web/src/app.css",
			kind: "update",
			diff: "@@ -1,2 +1,2 @@\n-color: red;\n+color: blue;\n gap: 4px;\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		},
	},
	{
		path: "web/src/lib/transcript.ts",
		itemId: "fc-2",
		turnId: "turn-2",
		editCount: 1,
		change: {
			path: "web/src/lib/transcript.ts",
			kind: "add",
			diff: "@@ -0,0 +1,2 @@\n+export const ok = true;\n+export const count = 2;\n",
			additions: 2,
			deletions: 0,
			diffOmitted: false,
		},
	},
];

describe("ChangedFilesDrawer", () => {
	afterEach(cleanup);

	test("renders non-modal drawer on wide viewports with filter, file selection, and unified/split toggle", async () => {
		const restore = stubNarrowSheet(false);
		try {
			const onClose = vi.fn();
			const { container } = render(ChangedFilesDrawer, {
				props: { open: true, files: sampleFiles, onClose },
			});
			const drawer = screen.getByRole("complementary", {
				name: "Changed files",
			});
			expect(drawer.getAttribute("aria-modal")).toBeNull();
			expect(container.querySelector("dialog")).toBeNull();
			expect(container.querySelector(".files-scrim")).toBeNull();
			expect(
				drawer.querySelector(
					"[role=alert],[role=status],[role=log],[aria-live],output",
				),
			).toBeNull();
			expect(drawer.querySelector(".point")).toBeNull();
			expect(drawer.textContent).toContain("2 files");
			expect(drawer.textContent).toContain("+3");
			expect(drawer.textContent).toContain("−1");

			await fireEvent.click(screen.getByRole("button", { name: "Split" }));
			expect(container.querySelectorAll("pre.diff.split")).toHaveLength(2);
			expect(container.querySelectorAll(".split-row").length).toBeGreaterThan(
				0,
			);

			await fireEvent.click(screen.getByRole("button", { name: "Unified" }));
			expect(container.querySelectorAll("pre.diff.split")).toHaveLength(0);

			const filter = screen.getByRole("searchbox", {
				name: "Filter changed files",
			});
			await fireEvent.input(filter, { target: { value: "transcript" } });
			expect(container.querySelectorAll(".drawer-diff-item")).toHaveLength(1);
			expect(drawer.textContent).toContain("web/src/lib/transcript.ts");
			expect(drawer.textContent).not.toContain("web/src/app.css");

			await fireEvent.input(filter, { target: { value: "" } });
			expect(container.querySelectorAll(".drawer-diff-item")).toHaveLength(2);

			await fireEvent.click(screen.getByTitle("web/src/app.css"));
			expect(container.querySelectorAll(".drawer-diff-item")).toHaveLength(1);
			await fireEvent.click(screen.getByRole("button", { name: "All files" }));
			expect(container.querySelectorAll(".drawer-diff-item")).toHaveLength(2);
		} finally {
			restore();
		}
	});

	test("opens a native modal dialog on narrow viewports with backdrop, Escape, cancel, IME, and close transitions", async () => {
		const restore = stubNarrowSheet(true);
		const showModalSpy = vi.spyOn(HTMLDialogElement.prototype, "showModal");
		const closeSpy = vi.spyOn(HTMLDialogElement.prototype, "close");
		try {
			const onClose = vi.fn();
			const view = render(ChangedFilesDrawer, {
				props: { open: true, threadId: "t1", files: sampleFiles, onClose },
			});
			await tick();
			const dialog = screen.getByRole("dialog", {
				name: "Changed files",
			}) as HTMLDialogElement;
			expect(dialog.tagName).toBe("DIALOG");
			expect(dialog.open).toBe(true);
			expect(showModalSpy).toHaveBeenCalledTimes(1);
			expect(view.container.querySelector(".files-scrim")).toBeNull();
			expect(dialog.contains(document.activeElement)).toBe(true);

			const surface = view.container.querySelector(
				".sheet-surface",
			) as HTMLElement;
			await fireEvent.pointerDown(surface);
			expect(onClose).toHaveBeenCalledTimes(0);

			await fireEvent.pointerDown(dialog);
			expect(onClose).toHaveBeenCalledTimes(1);

			await fireEvent.keyDown(dialog, { key: "Escape" });
			expect(onClose).toHaveBeenCalledTimes(2);

			await fireEvent(dialog, new Event("cancel", { cancelable: true }));
			expect(onClose).toHaveBeenCalledTimes(3);

			await fireEvent.compositionStart(dialog);
			await fireEvent.keyDown(dialog, { key: "Escape" });
			await fireEvent(dialog, new Event("cancel", { cancelable: true }));
			expect(onClose).toHaveBeenCalledTimes(3);
			await fireEvent.compositionEnd(dialog);
			await fireEvent.keyUp(dialog, { key: "Escape" });

			await fireEvent.keyDown(dialog, { key: "Escape" });
			expect(onClose).toHaveBeenCalledTimes(4);

			await view.rerender({
				open: false,
				threadId: "t1",
				files: sampleFiles,
				onClose,
			});
			await tick();
			expect(dialog.open).toBe(false);
			expect(closeSpy).toHaveBeenCalledTimes(1);
		} finally {
			closeSpy.mockRestore();
			showModalSpy.mockRestore();
			restore();
		}
	});

	test("resets filter query and selected file when switching threads", async () => {
		const restore = stubNarrowSheet(false);
		try {
			const view = render(ChangedFilesDrawer, {
				props: {
					open: true,
					threadId: "t1",
					files: sampleFiles,
					onClose: vi.fn(),
				},
			});
			const filter = screen.getByRole("searchbox", {
				name: "Filter changed files",
			}) as HTMLInputElement;
			await fireEvent.input(filter, { target: { value: "app.css" } });
			await fireEvent.click(screen.getByTitle("web/src/app.css"));
			expect(filter.value).toBe("app.css");

			await view.rerender({
				open: true,
				threadId: "t2",
				files: sampleFiles,
				onClose: vi.fn(),
			});
			await tick();
			expect(filter.value).toBe("");
			expect(view.container.querySelectorAll(".drawer-diff-item")).toHaveLength(
				2,
			);
		} finally {
			restore();
		}
	});
});
