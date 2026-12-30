const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const ts = require('typescript');
const src = fs.readFileSync(path.join(__dirname, '../src/utils/searchProgress.ts'), 'utf8');
const js = ts.transpileModule(src, {compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2022}}).outputText;
const exportsObj = {};
vm.runInNewContext(js, {exports:exportsObj, TextDecoder, DOMException});
const {readSearchProgressResponse:read, formatSearchSummary} = exportsObj;
test('completed search keeps the actual candidate, valid and filtered counts', () => {
  assert.equal(formatSearchSummary({total:42,verified_count:5,filtered_invalid:2}), '候选 42 · 有效（已验证） 5 · 已过滤 2');
  assert.equal(formatSearchSummary({total:0,verified_count:0,filtered_invalid:0}), '候选 0 · 有效（已验证） 0 · 已过滤 0');
  assert.equal(formatSearchSummary({total:42}), '候选 42');
});
function stream(lines, chunkSize=7) {
  const bytes = new TextEncoder().encode(lines);
  let i=0;
  return new Response(new ReadableStream({
    pull(controller) {
      if(i>=bytes.length){controller.close();return;}
      controller.enqueue(bytes.slice(i,i+chunkSize)); i+=chunkSize;
    }
  }), {headers:{'Content-Type':'application/x-ndjson; charset=utf-8'}});
}
const event = stage => JSON.stringify({type:'progress',progress:{stage,total:42,checked:8,valid:5,invalid:2}});
test('reads fragmented UTF-8 events and final result without a trailing newline', async()=>{
  const seen=[];
  const result=await read(stream([event('search'),event('check'),event('organize'),JSON.stringify({type:'result',status:200,response:{data:{items:[{title:'测试影片'}]}}})].join('\n')), p=>seen.push(p.stage));
  assert.equal(seen.join(','),'search,check,organize');
  assert.equal(result.response.data.items[0].title,'测试影片');
});
test('returns the original status from a streamed error',async()=>{
  const result=await read(stream(event('search')+'\n'+JSON.stringify({type:'result',status:429,response:{err_code:'search_busy'}})+'\n'),()=>{});
  assert.equal(result.status,429); assert.equal(result.response.err_code,'search_busy');
});
test('old JSON responses do not simulate progress or retry',async()=>{
  let seen=0;
  const result=await read(new Response(JSON.stringify({data:{items:[]}}),{headers:{'Content-Type':'application/json'}}),()=>seen++);
  assert.equal(result.status,200); assert.equal(seen,0);
});
test('a truncated stream is not treated as a successful empty search',async()=>{
  await assert.rejects(read(stream(event('search')+'\n'),()=>{}),/搜索连接中断/);
});
test('aborted requests do not deliver progress',async()=>{
  const ctrl=new AbortController();const seen=[];
  await assert.rejects(read(stream(event('search')+'\n'+event('check')+'\n'),p=>{seen.push(p.stage);ctrl.abort();},ctrl.signal),{name:'AbortError'});
  assert.equal(seen.join(','),'search');
});
