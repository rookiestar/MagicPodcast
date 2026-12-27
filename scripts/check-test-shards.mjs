import { readFileSync, writeFileSync } from "node:fs";
import { join, relative } from "node:path";

const [mode, folder, shard] = process.argv.slice(2);
const read = (name) => JSON.parse(readFileSync(join(folder, name), "utf8"));

function record() {
  const report = read("results.json");
  const manifest = {
    files: report.testResults.map((suite) => relative(process.cwd(), suite.name)),
    passed: report.numPassedTests,
    failed: report.testResults
      .filter((suite) => suite.status !== "passed")
      .map((suite) => ({
        file: relative(process.cwd(), suite.name),
        tests: suite.assertionResults
          .filter((test) => test.status === "failed")
          .map((test) => test.fullName),
      })),
  };
  if (shard === "1") {
    manifest.expected = read("list.json").map(({ file }) => relative(process.cwd(), file));
  }
  writeFileSync(join(folder, `coverage-${shard}.json`), JSON.stringify(manifest));
  if (!report.success || !manifest.files.length || !manifest.passed || manifest.failed.length) {
    throw new Error(`Shard ${shard} failed or ran no tests. See the test output.`);
  }
}

function verify() {
  const reports = [1, 2, 3].map((index) => read(`coverage-${index}.json`));
  const expected = new Set(reports[0].expected);
  const seen = new Set();
  const duplicates = new Set();
  let passed = 0;
  for (const report of reports) {
    if (!report.files.length || !report.passed || report.failed.length) {
      throw new Error(`Empty or failed shard: ${JSON.stringify(report.failed)}`);
    }
    passed += report.passed;
    for (const file of report.files) {
      if (seen.has(file)) duplicates.add(file);
      seen.add(file);
    }
  }
  const missing = [...expected].filter((file) => !seen.has(file));
  const extra = [...seen].filter((file) => !expected.has(file));
  if (!expected.size || missing.length || extra.length || duplicates.size) {
    throw new Error(JSON.stringify({ missing, extra, duplicates: [...duplicates] }));
  }
  console.log(`3/3 shards · ${seen.size} files · ${passed} tests passed`);
}

if (mode === "record" && /^[123]$/.test(shard)) record();
else if (mode === "verify") verify();
else throw new Error("Expected record <folder> <1|2|3> or verify <folder>");
