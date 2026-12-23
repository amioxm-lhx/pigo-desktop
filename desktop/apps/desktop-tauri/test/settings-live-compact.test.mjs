import { readFile } from "node:fs/promises";
import assert from "node:assert/strict";
import test from "node:test";
import { readSettingsSource } from "./helpers/source-contracts.mjs";

const sectionSource = await readFile(
  new URL("../src/features/settings/LiveCompactSection.tsx", import.meta.url),
  "utf8",
);
const settingsPageSource = await readSettingsSource();
const searchSource = await readFile(
  new URL("../src/lib/settings-search.ts", import.meta.url),
  "utf8",
);
const enSource = await readFile(
  new URL("../../../packages/i18n/src/locales/en/index.ts", import.meta.url),
  "utf8",
);
const zhSource = await readFile(
  new URL("../../../packages/i18n/src/locales/zh-CN/index.ts", import.meta.url),
  "utf8",
);
const keys = [
  "liveCompactTitle",
  "liveCompactEnabled",
  "liveCompactEnabledDesc",
  "liveCompactRecall",
  "liveCompactRecallDesc",
  "liveCompactStatsTitle",
  "liveCompactStats",
  "liveCompactStatsEmpty",
];

test("AI settings render the Live Compact card after Defaults", () => {
  const aiStart = settingsPageSource.indexOf('{tab === "ai" && settings && (');
  const shortcutsStart = settingsPageSource.indexOf('{tab === "shortcuts" && settings && (');
  assert.ok(aiStart >= 0 && shortcutsStart > aiStart);
  const aiSource = settingsPageSource.slice(aiStart, shortcutsStart);
  assert.ok(aiSource.indexOf("<LiveCompactSection ") > aiSource.indexOf('title={t("settings.defaultsTitle")}'));
});

test("the card writes settings.liveCompact and loads stats", () => {
  assert.match(sectionSource, /saveSettings\(\{ liveCompact: \{ \.\.\.live, \.\.\.next \} \}\)/);
  assert.match(sectionSource, /settings\.liveCompact/);
  assert.match(sectionSource, /api\s*\.liveCompactStats\(\)/);
  assert.match(sectionSource, /\.then\(loadStats\)/);
  assert.match(sectionSource, /useEffect\(\(\) => \{\s*loadStats\(\);/);
  assert.match(sectionSource, /role="switch"/);
  assert.match(sectionSource, /settings\.liveCompactStatsEmpty/);
});

test("settings search indexes the new AI rows", () => {
  const aiStart = searchSource.indexOf('id: "ai",');
  assert.ok(aiStart >= 0);
  const aiBlock = searchSource.slice(aiStart, searchSource.indexOf('id: "shortcuts",'));
  for (const key of ["liveCompactTitle", "liveCompactEnabled", "liveCompactRecall", "liveCompactStatsTitle"]) {
    assert.ok(aiBlock.includes(`"settings.${key}"`), `missing search key ${key}`);
  }
});

test("en and zh-CN catalogs carry the same keys and interpolation", () => {
  for (const key of keys) {
    assert.ok(enSource.includes(`${key}:`), `en missing ${key}`);
    assert.ok(zhSource.includes(`${key}:`), `zh-CN missing ${key}`);
  }
  for (const source of [enSource, zhSource]) {
    assert.match(source, /\{\{cuts\}\}.*\{\{tokens\}\}.*\{\{bytes\}\}/);
  }
});
