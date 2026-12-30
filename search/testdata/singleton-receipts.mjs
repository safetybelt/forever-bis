// Local artifact transport for the production receipt and writer protocol.
import {beginWriter,closeWriter,saveReceipt,precisionReceipt} from "../../.github/actions/dps-target/receipts.mjs";
import {copyFileSync,existsSync,mkdirSync,readFileSync,readdirSync,writeFileSync} from "node:fs";
import {basename,join} from "node:path";

const env=process.env, root=env.FIXTURE_ARTIFACTS;
const read=p=>JSON.parse(readFileSync(p,"utf8"));
const github=(...args)=>{
  if(args[0]==="run"){
    const dir=join(root,args[4]);
    const file=readdirSync(dir).find(f=>f!=="metadata");
    copyFileSync(join(dir,file),join(args.at(-1),file));
    return "";
  }
  if(args.includes("--paginate")){
    if(args.some(s=>s.endsWith("/jobs"))) return JSON.stringify([{jobs:[{name:"fast-specs (dps_warrior) / search-audit / target",conclusion:"failure"}]}]);
    if(args.some(s=>s.endsWith("/runs"))) return JSON.stringify([{workflow_runs:[env.LOGICAL,env.GITHUB_RUN_ID].map((id,i)=>({id,run_number:i+1,run_attempt:1,event:"workflow_dispatch",head_branch:"main"}))}]);
    const name=args.find(a=>a.startsWith("name=")).slice(5);
    const meta=join(root,name,"metadata");
    return JSON.stringify([{artifacts:existsSync(meta)?[read(meta)]:[]}]);
  }
  return JSON.stringify({run_number:args.at(-1).endsWith("/"+env.LOGICAL)?1:2,created_at:new Date(Date.now()-10000).toISOString(),event:"workflow_dispatch",path:".github/workflows/dps-acceptance.yml"});
};
const put=(name,path)=>{
  if(env.FAIL_RECEIPT===name) throw Error("upload failed before artifact creation");
  const dir=join(root,name), id=readdirSync(root).length+1;
  mkdirSync(dir);
  copyFileSync(path,join(dir,basename(path)));
  writeFileSync(join(dir,"metadata"),JSON.stringify({id,name,workflow_run:{id:env.GITHUB_RUN_ID,head_branch:"main",head_repository_id:7}}));
  return id;
};
const [mode,path]=process.argv.slice(2);
if(mode.startsWith("precision-")) await precisionReceipt(mode.slice(10),env,path,github,put);
else if(mode==="restore") console.log(JSON.stringify(await beginWriter(env,path,github,put)));
else if(mode==="save") await saveReceipt(env,path,github,put);
else if(mode==="close") await closeWriter(path,JSON.parse(env.SINGLETON_WRITER),put);
else throw Error("Unexpected fixture operation");
