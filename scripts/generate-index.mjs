// Deterministic, generated view of authored Piglet manifests. Never hand-edit index.json.
import { createHash } from 'node:crypto';
import { existsSync, readFileSync, readdirSync, writeFileSync, lstatSync } from 'node:fs';
import { resolve, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseDocument } from 'yaml';
import { packageEntry, readPackageRecords, readPackages } from './packages.mjs';
import { readArchonPlugins, readPaseoPlugins } from './archon-plugins.mjs';
import { npmName } from './npm-packages.mjs';
import { listingEntry, listingProblems, readListings } from './listings.mjs';
import { readPinnedKeys, readReceipts, releaseFromReceipt } from './receipts.mjs';
import Ajv from 'ajv';
import addFormats from 'ajv-formats';

export const root = fileURLToPath(new URL('../', import.meta.url));
const config = JSON.parse(readFileSync(join(root, 'catalog.config.json')));
const ajv = new Ajv({ allErrors: true, strictRequired: false });
addFormats(ajv);
const validIndex = ajv.compile(JSON.parse(readFileSync(join(root, 'index.schema.json'))));
const validMetadata = ajv.compile({ type: 'object', additionalProperties: false,
  required: ['featured', 'updatedAt', 'languages', 'notes'], properties: {
    // No status here: a Piglet is `available` exactly when a verified release receipt is committed, else `planned`.
    featured: { type: 'boolean' }, updatedAt: { type: 'string', format: 'date' },
    languages: { type: 'array', uniqueItems: true, items: { type: 'string', minLength: 1 } },
    notes: { type: 'array', items: { type: 'string', minLength: 1 } },
  } });
const validExternalPiglets = ajv.compile({
  type: 'array',
  items: {
    type: 'object',
    additionalProperties: false,
    required: ['id', 'name', 'description', 'maintainer', 'official', 'featured', 'status', 'languages', 'repository', 'source', 'manifestSha256', 'updatedAt'],
    properties: {
      id: { type: 'string', pattern: '^[a-z0-9][a-z0-9.-]*$', maxLength: 160 },
      name: { type: 'string', minLength: 1, maxLength: 160 },
      description: { type: 'string', minLength: 1, maxLength: 1000 },
      maintainer: { type: 'string', minLength: 1, maxLength: 160 },
      official: { type: 'boolean' },
      featured: { type: 'boolean' },
      status: { enum: ['planned'] },
      languages: { type: 'array', uniqueItems: true, items: { type: 'string', minLength: 1, maxLength: 40 } },
      repository: { type: 'string', format: 'uri', pattern: '^https://github\\.com/[^\\s/]+/[^\\s/]+$', maxLength: 1000 },
      source: {
        type: 'object',
        additionalProperties: false,
        required: ['type', 'spec', 'url'],
        properties: {
          type: { const: 'git' },
          spec: { type: 'string', pattern: '^git:https://[^\\s]+\\.git$', maxLength: 500 },
          url: { type: 'string', format: 'uri', pattern: '^https://[^\\s]+$', maxLength: 1000 },
        },
      },
      manifestSha256: { type: 'string', pattern: '^[0-9a-f]{64}$' },
      updatedAt: { type: 'string', format: 'date' },
      notes: { type: 'array', uniqueItems: true, items: { type: 'string', minLength: 1, maxLength: 1500 } },
    },
  },
});

const PLANNED_NOTE = 'Not released yet: no signed Piglet Binary is published and no remote install command is offered. The source composition is in this repository; see RELEASE-BLOCKERS.md.';
const EXTERNAL_PLANNED_NOTE = 'Not released yet: no signed Piglet Binary is published and no remote install command is offered. The source composition lives in its standalone Pi-in-Go repository.';

export function readManifests(directory = root) {
  return readdirSync(join(directory, 'piglets'), { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name, 'en')).map(dir => {
    if (!dir.isDirectory() || !/^[a-z0-9][a-z0-9.-]*$/.test(dir.name)) throw new Error('Invalid Piglet directory: ' + dir.name);
    const path = join(directory, 'piglets', dir.name, 'piglet.yaml');
    if (lstatSync(path).isSymbolicLink()) throw new Error('Piglet manifests must not be symlinks');
    const raw = readFileSync(path, 'utf8');
    const document = parseDocument(raw, { uniqueKeys: true });
    if (document.errors.length) throw document.errors[0];
    const manifest = document.toJS();
    if (manifest.name !== dir.name) throw new Error('Directory must match manifest.name');
    if (!/^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$/.test(manifest.release?.version)) throw new Error('Manifest must have release.version');
    const metadata = JSON.parse(readFileSync(join(directory, 'piglets', dir.name, 'catalog.json')));
    if (!validMetadata(metadata)) throw new Error(ajv.errorsText(validMetadata.errors));
    return { path, raw, manifest, metadata };
  });
}

export function readExternalPiglets(directory = root) {
  const path = join(directory, 'external-piglets.json');
  if (!existsSync(path)) return [];
  if (lstatSync(path).isSymbolicLink()) throw new Error('external-piglets.json must not be a symlink');
  const entries = JSON.parse(readFileSync(path, 'utf8'));
  if (!validExternalPiglets(entries)) throw new Error(`Invalid external-piglets.json: ${ajv.errorsText(validExternalPiglets.errors)}`);
  return [...entries].sort((a, b) => a.id.localeCompare(b.id, 'en'));
}

/** Every id and name a third-party listing must not take: Pigpen's own Piglets and components, in each form they are published. */
export function reservedNames(directory = root, manifests = readManifests(directory), external = readExternalPiglets(directory)) {
  const names = manifests.map(({ manifest }) => manifest.name);
  for (const entry of external) names.push(entry.id, entry.name);
  for (const { dir, manifest } of existsSync(join(directory, 'components')) ? readPackages(directory) : []) names.push(dir, manifest.name, `pigpen-${dir}`, npmName(dir));
  for (const { dir, descriptor } of existsSync(join(directory, 'components')) ? readArchonPlugins(directory) : []) names.push(dir, descriptor.name);
  for (const { dir, descriptor } of existsSync(join(directory, 'components')) ? readPaseoPlugins(directory) : []) names.push(dir, descriptor.id);
  return new Set(names.filter((name) => typeof name === 'string').map((name) => name.toLowerCase()));
}

export function validateIndex(index) {
  if (!validIndex(index)) throw new Error(ajv.errorsText(validIndex.errors));
}

export function generateIndex(directory = root, repository = config.repository) {
  if (!/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/.test(repository)) throw new Error('Invalid repository');
  const manifests = readManifests(directory);
  // A Package is listed once its release record is committed, and then only as `available`: the record is checked
  // against the git tag it names and the entry is built from the tagged tree (packages.mjs).
  // A Piglet is `available` exactly when a committed receipt verifies: signed by a key pinned in release-keys/, for this
  // repository, this Piglet, this version and its tag (receipts.mjs). The receipt's own public key is never trusted.
  const keys = readPinnedKeys(directory);
  const receipts = readReceipts(directory, { keys, repository });
  for (const name of receipts.keys()) if (!manifests.some(({ manifest }) => manifest.name === name)) throw new Error(`releases/piglets/${name}: there is no Piglet manifest piglets/${name}`);
  const external = readExternalPiglets(directory);
  const released = [...readPackageRecords(directory)].map(([name, record]) => ({ record, entry: packageEntry(name, record, { directory, repository }) }));
  const index = { schemaVersion: 1, updatedAt: [...manifests.map(m => m.metadata.updatedAt), ...external.map(e => e.updatedAt), ...released.map(({ record }) => record.date)].sort().at(-1),
    entries: [...manifests.map(({ manifest, metadata, raw }) => pigletEntry({ manifest, metadata, raw }, receipts.get(manifest.name) ?? [], { repository, keys })), ...external.map(externalPigletEntry), ...released.map(({ entry }) => entry)] };
  // Third-party listings (listings/<id>.json): official: false, the real maintainer, pinned to a full commit.
  const found = readListings(join(directory, 'listings'));
  const problems = listingProblems(found, { reserved: reservedNames(directory, manifests, external), repository });
  if (problems.length) throw new Error(`Invalid third-party listings:\n${problems.join('\n')}`);
  const listed = found.map(({ listing }) => listing);
  index.entries.push(...listed.map(listingEntry));
  index.updatedAt = [index.updatedAt, ...listed.map((listing) => listing.verified.date)].sort().at(-1);
  const ids = index.entries.map((entry) => entry.id);
  const clash = ids.find((id, at) => ids.indexOf(id) !== at);
  if (clash) throw new Error(`Two index entries have the id ${clash}`);
  validateIndex(index);
  return index;
}

function pigletEntry({ manifest, metadata, raw }, receipts, { repository, keys }) {
  const releases = receipts.map((verified) => releaseFromReceipt(verified, { repository, keys, ref: config.ref }));
  const newest = releases[0];
  return {
      id: manifest.name, kind: 'piglet', name: manifest.name, description: manifest.description,
      maintainer: repository.split('/')[0], official: false, featured: metadata.featured,
      status: newest ? 'available' : 'planned', languages: metadata.languages, repository: 'https://github.com/' + repository,
      source: { type: 'git', spec: 'git:https://github.com/' + repository + '.git',
        url: `https://github.com/${repository}/tree/${config.ref}/piglets/${manifest.name}` },
      // Hash the manifest's content, not its checkout: a Windows working tree (core.autocrlf)
      // has CRLF where the repository has LF, so hashing raw bytes would make the committed
      // index impossible to reproduce on Windows and `--check` fail there alone.
      manifestSha256: createHash('sha256').update(raw.replace(/\r\n/g, '\n')).digest('hex'),
      releases, notes: [newest ? availableNote(newest) : PLANNED_NOTE, ...metadata.notes],
  };
}

function externalPigletEntry(entry) {
  return {
    id: entry.id, kind: 'piglet', name: entry.name, description: entry.description,
    maintainer: entry.maintainer, official: entry.official, featured: entry.featured,
    status: entry.status, languages: entry.languages, repository: entry.repository,
    source: entry.source, manifestSha256: entry.manifestSha256,
    releases: [], notes: [EXTERNAL_PLANNED_NOTE, ...(entry.notes ?? [])],
  };
}

const availableNote = (release) => `Signed Piglet Binaries for ${release.platforms.join(', ')} from release ${release.version}, signed with ${release.verificationKey.id}. Pull one with the command above, after checking that key against ${release.verificationKey.publicKeyUrl}. pig pins the signer on the first pull.`;

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const text = JSON.stringify(generateIndex(), null, 2) + '\n';
  const target = join(root, 'index.json');
  if (process.argv.includes('--check')) {
    if (readFileSync(target, 'utf8') !== text) throw new Error('index.json is stale; run npm run generate');
    console.log('Piglets index matches the manifests');
  } else {
    writeFileSync(target, text);
    console.log('Generated index.json from Piglet manifests');
  }
}
