/**
 * Pre-filled instruction for the conversation half of building an index.
 *
 * It names `aoci_rules` and nothing else: that is the minimal entry point the
 * project's `AGENTS.md` declares, and the order of `aoci_maintain`,
 * `aoci_update_entry` and the batch mechanics belong to the live Guide. The
 * official rules forbid reconstructing that workflow in a wrapper, and a
 * prompt that hardcoded it would be wrong as soon as the tool changes.
 */
const ZH = [
  "为当前项目建立 AOCI 认知索引。",
  "",
  "先调用 aoci_rules 取得本会话的运行时契约，然后严格按它、项目 AGENTS.md 里的 AOCI 协议、以及 aoci 返回的 Guide 执行——不要自行猜测或简化流程。",
  "",
  "索引可能较大：按 aoci 给出的批次逐批写入，直到 remaining 为 0。批次内部的步骤不必逐批问我，只在需要我批准、或确实无法继续时停下。",
  "如果有子代理，可以按 Maintain 给出的 siblings 并行作者。",
  "",
  "完成后用 aoci check 复核，并告诉我：已写入多少条目、还剩多少文件未覆盖、是否 aligned。",
  "如果看不到 aoci_* 工具，先运行 aoci --repo . status 报告状态，不要编造条目。",
].join("\n");

const EN = [
  "Build the AOCI cognition index for this project.",
  "",
  "Call aoci_rules first to get the runtime contract for this session, then follow it, the AOCI protocol in the project's AGENTS.md, and the Guide aoci returns — do not guess or simplify that workflow.",
  "",
  "The index may be large: write it batch by batch as aoci issues them, until remaining is 0. Internal steps inside a batch do not need my confirmation; stop only when you need my approval or genuinely cannot continue.",
  "If subagents are available, you may author Maintain's sibling batches in parallel.",
  "",
  "When it is done, re-check with aoci check and tell me how many entries were written, how many files are still uncovered, and whether it is aligned.",
  "If the aoci_* tools are missing, run aoci --repo . status and report what it says instead of inventing entries.",
].join("\n");

export function aociBuildPrompt(language?: string): string {
  return language?.toLowerCase().startsWith("zh") ? ZH : EN;
}