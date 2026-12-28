const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm'),ts=require('typescript');
const src=fs.readFileSync(path.join(__dirname,'../src/utils/playbackRecovery.ts'),'utf8');
const js=ts.transpileModule(src,{compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2022}}).outputText;
const exp={};vm.runInNewContext(js,{exports:exp});
test('consecutive refreshes are bounded until sustained playback',()=>{
 const b=new exp.SourceRecoveryBudget();
 assert.equal(b.take('file:4k'),true);assert.equal(b.take('file:4k'),true);assert.equal(b.take('file:4k'),false);
 assert.equal(b.take('file:1080p'),true);b.healthy('file:4k');assert.equal(b.take('file:4k'),true);
});
test('auth errors refresh; status zero does not prove CORS',()=>{
 assert.equal(exp.sourceFailureKind('networkError','fragLoadError',403),'expired');
 assert.equal(exp.sourceFailureKind('networkError','fragLoadError',0),'network_or_cors');
 assert.equal(exp.sourceFailureKind('networkError','fragLoadTimeOut',0),'network');
 assert.equal(exp.sourceFailureKind('mediaError','bufferAppendError',0),'media');
});
