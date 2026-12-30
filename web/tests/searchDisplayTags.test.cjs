const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const ts = require('typescript');
const src = fs.readFileSync(path.join(__dirname, '../src/utils/searchDisplayTags.ts'), 'utf8');
const js = ts.transpileModule(src, {compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2022}}).outputText;
const exportsObj = {};
vm.runInNewContext(js, {exports:exportsObj});
const {searchDisplayTags} = exportsObj;
test('title-derived episode label replaces validation-based tags', () => {
  const tags = ['4K', 'HDR', '更5集', '实1集', '第21集', '全24集', '1-5集', '5个文件'];
  assert.equal(JSON.stringify(searchDisplayTags({tags,episode_label:'第21集'})), JSON.stringify(['4K','HDR','第21集']));
  assert.equal(JSON.stringify(searchDisplayTags({tags,episode_label:'更至5集'})), JSON.stringify(['4K','HDR','更至5集']));
  assert.equal(JSON.stringify(searchDisplayTags({tags})), JSON.stringify(['4K','HDR']));
  assert.equal(tags.length,8);
});
