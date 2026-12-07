// v12 口径：与 fair11.cjs 同判据，仅换数据源（mine_v12.json）并把「可比」分母改成按 orig 实际条数。
const fs=require("fs");
const o=JSON.parse(fs.readFileSync(require("path").join(__dirname,"orig_full.json"),"utf8"));
const v=JSON.parse(fs.readFileSync(require("path").join(__dirname,"mine_v12.json"),"utf8"));
const ov=o.pages||o, vv=v.pages||v;
const strip=s=>String(s==null?"":s).replace(/\s+/g,"").replace(/kuboard|kubuddy/gi,"BRAND");
const isList=x=>(x.th||[]).length>0;
let both=0, actOk=0, dataOnly=0, thOk=0, thSkip=0;
const actDiffs=[], dataDiffs=[];
for(const op of ov){
  const vp=vv.find(x=>x.path===op.path); if(!vp) continue;
  const thO=(op.th||[]).map(strip).join("|"), thV=(vp.th||[]).map(strip).join("|");
  if(!isList(op)&&!isList(vp)){ thSkip++; continue; }
  if(thO===thV) thOk++;
  const ro=op.rows||0, rv=vp.rows||0;
  if(ro>0&&rv>0){
    both++;
    const a=strip((op.firstRow||[]).slice(-1)[0]), b=strip((vp.firstRow||[]).slice(-1)[0]);
    if(a===b) actOk++; else actDiffs.push({path:op.path,a,b});
  } else if((ro===0)!==(rv===0)){
    dataOnly++; dataDiffs.push({path:op.path, ro, rv});
  }
}
console.log("th: 一致 "+thOk+" / 可比 "+(ov.length-thSkip)+"（两边都无表头的页 "+thSkip+" 条不计）");
console.log("行操作: 可比 "+both+"，一致 "+actOk+"，不一致 "+(both-actOk));
console.log("行数一侧为空: "+dataOnly);
console.log("\n-- 行操作真差异 --");
for(const d of actDiffs) console.log(d.path+"\n  O="+d.a+"\n  V="+d.b);
console.log("\n-- 一侧 0 行（数据/渲染）--");
for(const d of dataDiffs) console.log(d.path+"  rows O/V = "+d.ro+"/"+d.rv);
