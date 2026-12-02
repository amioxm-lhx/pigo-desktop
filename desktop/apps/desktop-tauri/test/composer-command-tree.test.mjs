import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFile } from "node:fs/promises";
import { fileURLToPath, pathToFileURL } from "node:url";
import test from "node:test";

const read = (path) => readFile(new URL(path, import.meta.url), "utf8");
const treePath = fileURLToPath(new URL("../src/hooks/command-tree.ts", import.meta.url));
const treeUrl = pathToFileURL(treePath).href;

// command-tree.ts has only type imports, so Node's type stripping can execute
// it directly. A tiny child process runs the REAL grouping logic and returns
// plain JSON; the assertions below stay in node:test.
const runner = `
import { buildCommandRows, namespaceOf } from ${JSON.stringify(treeUrl)};
const cmd = (name, kind = "skill", ranges = [[0, 3]]) => ({
  kind: "command",
  command: { name, kind, title: name.split("/").pop(), description: "desc" },
  match: { score: 1, ranges },
  label: name,
  labelRanges: ranges,
  depth: 0,
});
const NS = "local.pi-matt-workflow";
const leaves = ["tdd", "teach", "triage", "wizard", "handoff", "to-spec", "ask-matt", "grill-me"];
const nsItems = leaves.map((leaf) => cmd(NS + "/" + leaf));
const plain = [cmd("code-to-spec"), cmd("architecture-diagram")];
const shape = (rows) => rows.map((r) => r.kind === "group"
  ? { kind: "group", path: r.path, count: r.count, expanded: r.expanded, commandKind: r.commandKind, matched: r.matched, key: r.key }
  : { kind: r.kind, label: r.label, name: r.command ? r.command.name : null, depth: r.depth, ranges: r.labelRanges });
const collapsed = buildCommandRows([...plain, ...nsItems], "", {});
const searched = buildCommandRows([...nsItems], "tdd", {});
const overridden = buildCommandRows([...nsItems], "tdd", { ["skill:" + NS]: false });
const forcedOpen = buildCommandRows([...nsItems], "", { ["skill:" + NS]: true });
const lone = buildCommandRows([cmd("ns/only")], "", {});
const rebased = buildCommandRows([cmd("ns/tdd", "skill", [[3, 6]]), cmd("ns/teach")], "tdd", {});
const mixed = buildCommandRows([cmd("compact", "builtin"), cmd("ns/a"), cmd("ns/b")], "", {});
process.stdout.write(JSON.stringify({
  namespace: [namespaceOf(NS + "/tdd"), namespaceOf("code-to-spec"), namespaceOf("/leading")],
  collapsed: shape(collapsed),
  searched: shape(searched),
  overridden: shape(overridden),
  forcedOpen: shape(forcedOpen),
  lone: shape(lone),
  rebased: shape(rebased),
  mixed: shape(mixed),
}));
`;

const results = JSON.parse(
  execFileSync(
    process.execPath,
    ["--experimental-strip-types", "--input-type=module", "-e", runner],
    { encoding: "utf8" },
  ),
);

const [hook, autocomplete, input, styles, zhCN] = await Promise.all([
  read("../src/hooks/use-composer-autocomplete.ts"),
  read("../src/components/ComposerAutocomplete.tsx"),
  read("../src/features/chat/composer/ComposerInput.tsx"),
  read("../src/styles/composer-autocomplete.css"),
  read("../../../packages/i18n/src/locales/zh-CN/index.ts"),
]);

test("a plugin skill id has a namespace, a plain command does not", () => {
  assert.deepEqual(results.namespace, ["local.pi-matt-workflow", null, null]);
});

test("an empty query collapses a whole plugin family into one row", () => {
  const rows = results.collapsed;
  assert.equal(rows.length, 3, "2 plain rows + 1 namespace header instead of 10 rows");
  const group = rows.find((row) => row.kind === "group");
  assert.ok(group);
  assert.equal(group.path, "local.pi-matt-workflow");
  assert.equal(group.count, 8);
  assert.equal(group.expanded, false);
  assert.equal(group.commandKind, "skill");
  assert.equal(group.matched, false, "never a direct keyboard hit");
  assert.equal(group.key, "skill:local.pi-matt-workflow");
});

test("a non-empty query expands groups so search hits are never hidden", () => {
  const leaves = results.searched.filter((row) => row.kind === "command" && row.depth === 1);
  assert.equal(leaves.length, 8);
  const tdd = leaves.find((row) => row.label === "tdd");
  assert.ok(tdd);
  assert.equal(tdd.name, "local.pi-matt-workflow/tdd", "accept still inserts the full id");
  assert.deepEqual(tdd.ranges, [], "ranges on the prefix do not leak onto the leaf");
});

test("leaf highlight ranges are rebased onto the short label", () => {
  const leaf = results.rebased.find((row) => row.kind === "command" && row.label === "tdd");
  assert.deepEqual(leaf.ranges, [[0, 3]]);
});

test("a manual override wins over search auto-expansion", () => {
  assert.equal(results.overridden.length, 1);
  assert.equal(results.overridden[0].kind, "group");
  assert.equal(results.overridden[0].expanded, false);
  assert.equal(results.forcedOpen.length, 9, "header + 8 children");
});

test("a namespace with a single member stays a normal row", () => {
  assert.equal(results.lone.length, 1);
  assert.equal(results.lone[0].kind, "command");
  assert.equal(results.lone[0].label, "ns/only");
});

test("each kind segment keeps its own header position", () => {
  assert.equal(results.mixed[0].kind, "command");
  assert.equal(results.mixed[1].kind, "group");
  assert.equal(results.mixed[1].commandKind, "skill");
});

test("the visible flat list is wired into the autocomplete state machine", () => {
  assert.match(hook, /import \{ buildCommandRows, type AutocompleteItem \} from "\.\/command-tree"/);
  assert.match(hook, /return buildCommandRows\(base, trigger\.query, groupOverrides\)/);
  assert.match(hook, /const toggleGroup = useCallback/);
  assert.match(hook, /const handleTreeKey = useCallback/);
  assert.match(hook, /const highlightIsGroup = open && items\[highlight\]\?\.kind === "group"/);
  // Folding must not reset the highlight: only a new query or a fresh source does.
  assert.match(hook, /\}, \[itemsKey, sourceReady\]\)/);
});

test("namespace headers are real rows with a chevron and a toggle", () => {
  assert.match(autocomplete, /className=\{`\$\{rowClass\} composer-ac-group`\}/);
  assert.match(autocomplete, /aria-expanded=\{item\.expanded\}/);
  assert.match(autocomplete, /IconChevronRight/);
  assert.match(autocomplete, /ac\.toggleGroup\(index\)/);
  assert.match(autocomplete, /item\.kind === "group"/);
  assert.match(autocomplete, /Highlighted text=\{item\.label\} ranges=\{item\.labelRanges\}/);
});

test("keyboard drives the tree and Enter toggles instead of inserting", () => {
  assert.match(input, /composerAc\.handleTreeKey\(event\.key\)/);
  assert.match(input, /if \(composerAc\.highlightIsGroup\)/);
  assert.match(input, /composerAc\.toggleGroup\(composerAc\.highlight\)/);
  assert.match(styles, /\.composer-ac-group\[aria-expanded="true"\] \.composer-ac-chevron/);
  assert.match(styles, /rotate\(90deg\)/);
  assert.match(zhCN, /slashGroupItems: "\{\{n\}\} 项"/);
});
