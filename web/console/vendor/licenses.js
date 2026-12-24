// Writes the licenses of the npm packages that esbuild bundled into the Console's vendor modules (Dockerfile): each
// package's name, version and license, then its license's text. It reads esbuild's metafile, which names every file
// that went into a bundle, and writes one text file beside the bundles.
//
//   node vendor/licenses.js <metafile> <output>
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const [metafilePath, outputPath] = process.argv.slice(2);
const inputs = Object.keys(JSON.parse(readFileSync(metafilePath, "utf8")).inputs);

// packageDirs are the packages' directories, once each, in the order of their names.
const packageDirs = [...new Set(inputs.flatMap((input) => {
  const match = /^(.*node_modules\/(?:@[^/]+\/)?[^/]+)\//.exec(input);
  return match ? [match[1]] : [];
}))].sort();

const notices = packageDirs.map((dir) => {
  const { name, version, license, licenses } = JSON.parse(readFileSync(join(dir, "package.json"), "utf8"));
  const licenseFiles = readdirSync(dir).filter((file) => /^(licen[sc]e|copying)/i.test(file)).sort();
  const texts = licenseFiles.map((file) => readFileSync(join(dir, file), "utf8").trim());
  // An older package lists its licenses rather than naming one.
  const licenseName = license ?? licenses?.map((l) => l.type).join(" OR ");
  return [`${name}@${version} (${licenseName})`, ...texts].join("\n\n");
});
writeFileSync(outputPath, notices.join("\n\n" + "-".repeat(80) + "\n\n") + "\n");
