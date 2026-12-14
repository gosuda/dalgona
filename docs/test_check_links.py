from pathlib import Path
from tempfile import TemporaryDirectory
from unittest import TestCase

from check_links import check


class HeadingLinks(TestCase):
    def setUp(self) -> None:
        directory = TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.page = self.root / "a.md"

    def test_markup_is_not_part_of_the_fragment(self) -> None:
        for heading, valid, invalid in (
            ("_Title_ ##", "title", "_title_"),
            ("__Some_name__!", "some_name", "__some_name__"),
            ("[_Read Me_](a.md)", "read-me", "read-meamd"),
            ("`_Title_`", "_title_", "title"),
            ("``[x](a.md)``", "xamd", "x"),
            ("``[x](missing.md)``", "xmissingmd", "x"),
            ("_Use `some_name`_", "use-some_name", "_use-some_name_"),
            ("Title ###", "title", "title-"),
        ):
            with self.subTest(heading=heading):
                self.page.write_text(f"## {heading}\n[x](#{valid})\n[y](#{invalid})\n", encoding="utf-8")
                self.assertEqual(check(self.root), [f"{self.page}:3: missing fragment #{invalid}"])

    def test_indented_heading_counts_toward_duplicate_ids(self) -> None:
        self.page.write_text("  ## Title ##\n## Title\n[x](a.md#title-1)\n", encoding="utf-8")
        self.assertEqual(check(self.root), [])

    def test_fenced_headings_cannot_satisfy_links(self) -> None:
        for fence in ("```", "~~~"):
            with self.subTest(fence=fence):
                self.page.write_text(
                    f"{fence}md\n# hidden\n[x](missing.md)\n{fence}\n[x](#hidden)\n", encoding="utf-8"
                )
                self.assertEqual(check(self.root), [f"{self.page}:5: missing fragment #hidden"])

    def test_directory_links_cannot_have_fragments(self) -> None:
        self.page.write_text("[x](./)\n[y](./#missing)\n", encoding="utf-8")
        self.assertEqual(check(self.root), [f"{self.page}:2: fragment #missing on directory ./#missing"])
