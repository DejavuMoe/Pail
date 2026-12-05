import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { checkRelease, requiredJobs } from './check-release.mjs';

const sha = 'a'.repeat(40);
function fixture(change = () => {}) {
  return path => {
    const workflow = path.includes('codeql') || path.includes('/runs/2') ? 'codeql.yml' : 'ci.yml';
    const run = {
      id: workflow === 'ci.yml' ? 1 : 2, head_sha: sha, head_branch: 'master',
      path: `.github/workflows/${workflow}`, repository: { full_name: 'DejavuMoe/Pail' },
      event: 'push', status: 'completed', conclusion: 'success', run_attempt: 1,
      html_url: `https://github.com/DejavuMoe/Pail/actions/runs/${workflow}`,
    };
    let result;
    if (path.includes('/workflows/')) result = [{ workflow_runs: [run] }];
    else if (path.includes('/jobs?')) result = [{ jobs: requiredJobs[workflow].map(name => ({
      name, head_sha: sha, status: 'completed', conclusion: 'success',
    })) }];
    else result = [run];
    change(result, path);
    return result;
  };
}

test('requires every job for the exact source commit', () => {
  assert.equal(checkRelease('DejavuMoe/Pail', sha, fixture()).length, 2);
});

const shards = requiredJobs['ci.yml'].filter(name => / (core|desktop-\d+)$/.test(name));

// Renaming a job or adding a matrix entry must update the release gate too.
test('requires the job names the CI workflow produces', () => {
  const ci = readFileSync(new URL('../.github/workflows/ci.yml', import.meta.url), 'utf8').replace(/\r\n/g, '\n');
  const names = [...ci.matchAll(/^ {4}name: ([^$\n]+)$/gm)].map(m => m[1]);
  for (const m of ci.matchAll(/^ {10}- \{target: ([^,}]+), runner: [^,}]+(?:, part: ([^,}]+))?\}$/gm)) {
    names.push(`Test ${m[1]}${m[2] ? ` ${m[2]}` : ''}`);
  }
  for (const part of ci.match(/^ {8}part: \[([^\]]+)\]$/m)[1].split(/,\s*/)) names.push(`Race ${part}`);
  for (const config of ci.match(/^ {8}config: \[([^\]]+)\]$/m)[1].split(/,\s*/)) names.push(`Staticcheck ${config}`);
  assert.deepEqual([...names].sort(), [...requiredJobs['ci.yml']].sort());
  assert.equal(shards.length, 10);
});

// Each Staticcheck job runs one line of the matrix file, by its name, and
// staticcheck accepts only plain names there.
test('has a Staticcheck job for every line of the staticcheck matrix', () => {
  const matrix = readFileSync(new URL('../.github/staticcheck.matrix', import.meta.url), 'utf8').replace(/\r\n/g, '\n');
  const lines = matrix.split('\n').filter(Boolean).map(line => line.split(':')[0]);
  const jobs = requiredJobs['ci.yml'].filter(name => name.startsWith('Staticcheck ')).map(name => name.slice('Staticcheck '.length));
  assert.deepEqual([...lines].sort(), [...jobs].sort());
  for (const line of lines) assert.match(line, /^[A-Za-z_][A-Za-z0-9_]*$/);
});

for (const name of shards) {
  test(`requires successful ${name} before releasing`, () => {
    for (const state of ['missing', 'skipped', 'failure']) {
      assert.throws(() => checkRelease('DejavuMoe/Pail', sha, fixture((result, path) => {
        if (!path.includes('/runs/1/jobs?')) return;
        if (state === 'missing') result[0].jobs = result[0].jobs.filter(job => job.name !== name);
        else result[0].jobs.find(job => job.name === name).conclusion = state;
      })), new RegExp(name));
    }
  });
}

for (const [field, value] of Object.entries({
  head_sha: 'b'.repeat(40), head_branch: 'main', path: '.github/workflows/other.yml',
  event: 'pull_request', status: 'in_progress', conclusion: 'failure',
  repository: { full_name: 'someone/Pail' },
})) {
  test(`rejects invalid workflow ${field}`, () => {
    assert.throws(() => checkRelease('DejavuMoe/Pail', sha, fixture((result, path) => {
      if (path.includes('/workflows/')) result[0].workflow_runs[0][field] = value;
    })));
  });
}

for (const state of ['missing', 'skipped', 'failure', 'wrong-sha']) {
  test(`rejects ${state} jobs`, () => {
    assert.throws(() => checkRelease('DejavuMoe/Pail', sha, fixture((result, path) => {
      if (!path.includes('/jobs?')) return;
      if (state === 'missing') result[0].jobs.pop();
      else if (state === 'wrong-sha') result[0].jobs[0].head_sha = 'b'.repeat(40);
      else result[0].jobs[0].conclusion = state;
    })));
  });
}

test('fails closed on absent checks, API errors and changed attempts', () => {
  assert.throws(() => checkRelease('DejavuMoe/Pail', sha, () => [{ workflow_runs: [] }]));
  assert.throws(() => checkRelease('DejavuMoe/Pail', sha, () => { throw new Error('API unavailable'); }));
  assert.throws(() => checkRelease('DejavuMoe/Pail', sha, fixture((result, path) => {
    if (/\/runs\/\d+$/.test(path)) result[0].run_attempt++;
  })));
});
