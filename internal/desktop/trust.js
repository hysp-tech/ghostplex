'use strict';

// The UI only proposes a scope. The bridge binds the grant to the actual
// account and selection and evaluates it again at the point of execution.
const trustModes={ask:'Ask me',rules:'Approve for me',full:'Full access'};
const trustScopes={task:'This reply',thread:'This thread',workspace:'All eligible workspace threads'};
function trustField(label,input) {
  const field=el('label','trustField',label); field.append(input); return field;
}
function trustChoice(label,checked=false) {
  const row=el('label','row trustChoice'), box=el('input'); box.type='checkbox'; box.checked=checked;
  row.append(box,el('span','',label)); return {row,box};
}
function trustGrid(...items) {const grid=el('div','trustGrid');grid.append(...items);return grid;}
function trustInput(value, max) {
  const input=el('input');input.value=value;
  if(max){input.type='number';input.min=1;input.max=max;input.required=true;}
  return input;
}
function grantFields(root,{resource:x,client,tool,reviewer,op,base,version,thread}) {
  const full=tool==='full', inline=!!op, github=x.Kind==='github';
  const writePR=github && (tool==='github_file_pr' || full && x.Permission==='write' && x.Account);
  const hasPath=['github_file_pr','github_read_file','local_read_file','git_stage_file','local_list_files'].includes(tool);
  const scopes=Object.entries(trustScopes).filter(([k])=> k==='thread' || (!full && (k==='workspace'?x.Kind!=='worktree':inline)));
  if(inline)scopes.unshift(['','Approve once only']);
  const scope=resourceSelect(scopes,inline?'':'thread','Approval scope');
  root.append(trustField(inline?'When you approve & continue':'Applies to',scope));
  const pane=el('div'),minutes=trustInput(full?15:60,full?480:43200),uses=trustInput(3,100);
  const pattern=trustInput(op?.path || '');pattern.placeholder=tool==='local_list_files'?'Blank for root':'e.g. README.md or docs/*.md';
  pattern.required=hasPath && tool!=='local_list_files';
  const branch=trustInput(base || x.Branch || 'main');branch.readOnly=!!(x.Branch || base);branch.required=!!writePR;
  const pathField=trustField('File or narrow pattern',pattern);
  if(hasPath)pane.append(pathField);
  if(writePR)pane.append(trustField('New ghostplex/ branch → exact base',branch));
  pane.append(trustGrid(trustField('Expires after (minutes)',minutes),trustField('Maximum future uses',uses)));
  const peer=tool==='github_file_pr' && reviewer && reviewer!==client ? reviewer : '';
  const review=trustChoice(`Require ${harnessNames[peer]} approval. Share the PR title, description, repository, branch, base and full before/after file with that provider. Additional charges may apply.`);
  const fallback=trustChoice('Review all other eligible files in this repository when no specific rule matches.');
  if(peer){pane.append(review.row);if(!inline)pane.append(fallback.row);}
  const summary=el('div','trustSummary');
  const consent=trustChoice('Allow these future actions without asking me and send their results to this harness.');
  const warning=el('small','repoError');warning.setAttribute('role','alert');
  pane.append(summary,consent.row,warning);root.append(pane);
  function update(){
    consent.box.checked=false; warning.textContent='';pane.hidden=!scope.value;
    fallback.row.hidden=!review.box.checked;
    if(!review.box.checked)fallback.box.checked=false;
    pathField.hidden=pattern.disabled=fallback.box.checked;
    minutes.max=scope.value==='task'?10:full?480:43200;
    const operation=full?'Eligible reads'+(writePR?' and single-file draft PRs':x.Kind==='worktree' && x.Permission==='write'?' and staging':''):resourceActions[tool];
    summary.replaceChildren(el('strong','',`Mira · ${harnessNames[client]} → ${x.Name} · ${x.Health || 'Local'}`),
      el('div','',[operation,fallback.box.checked?'All unmatched eligible files':hasPath && pattern.value,writePR?'ghostplex/* → '+branch.value:x.Branch,review.box.checked && 'Reviewed by '+harnessNames[peer]].filter(Boolean).join(' · ')),
      el('small','',`${scope.value==='workspace'?trustScopes.workspace:'#'+thread+' · '+trustScopes[scope.value]} · ${minutes.value} min · ${uses.value} uses · ID ${x.ID}`));
  }
  scope.onchange=()=>{minutes.value=scope.value==='task'?10:full?15:60;update();};
  for(const input of [pattern,branch,minutes,uses,review.box,fallback.box])input.oninput=update;
  update();
  return (preview=false)=>{
    if(!scope.value)return undefined;
    if(!preview){
      for(const input of [pattern,branch,minutes,uses])if(!input.reportValidity())return false;
      if(!consent.box.checked){warning.textContent='Confirm the scope above, or choose Approve once only.'; consent.box.focus();return false;}
    }
    return {Version:version,Scope:scope.value,Tool:tool,Minutes:+minutes.value,Uses:+uses.value,Fallback:fallback.box.checked,Pattern:hasPath && !fallback.box.checked?pattern.value.trim():'',Branch:writePR?branch.value.trim():'',Reviewer:review.box.checked?peer:'',Consent:consent.box.checked};
  };
}
function rememberApproval(body,plan,v,t){
  const x=v.Conversation.Resources.Items.find(x=>x.ID===plan.Op.id);
  if(!x)return;
  const card=el('section','trustCard');body.append(card);
  return grantFields(card,{resource:x,client:t.Harness,tool:plan.Op.tool,reviewer:plan.Reviewer,op:plan.Op,base:plan.FilePR?.Base,version:plan.TrustVersion,thread:v.Thread});
}

async function openTrust(v,client,tab='Thread') {
  const dialog=$('trustDialog'),body=$('trustBody'),tabs=$('trustTabs'),status=$('trustStatus'),pause=$('trustPause');
  if(dialog.open)return;
  const {WorkspaceID}=v, Thread=v.Thread || 'main';
  const send=(action,args={})=>call(action,{Thread,...args},WorkspaceID);
  let data,busy=false;
  const card=(...children)=>{const node=el('section','trustCard');node.append(...children);body.append(node);return node;};
  const text=value=>el('p','note',value);
  $('trustWhere').textContent=literal(`${activeWorkspace(v)?.Name || v.Project} · #${Thread}`);
  $('trustClose').onclick=()=>dialog.close();
  dialog.oncancel=e=>{if(busy)e.preventDefault();};
  dialog.onclose=()=>{body.replaceChildren();tabs.replaceChildren();pause.onclick=null;};
  async function load(action,args,next=tab){
    if(busy)return;
    busy=dialog.inert=true; status.textContent='Checking permissions…';
    try{
      if(action)await send(action,{Trust:{Version:data.Version},...args});
      data=await send('trustCenter');
      if(state.WorkspaceID!==WorkspaceID){dialog.close();return;}
      if(data.Effective==='full' && !data.Rules?.some(g=>g.Tool==='full' && g.Thread===Thread && g.Client===client))data.Effective='ask';
      tab=next;render();
      if(action)await refresh(true);
    }catch(e){status.textContent=literal(e.message);}
    finally{busy=dialog.inert=false;}
  }
  function render(){
    tabs.replaceChildren();body.replaceChildren();body.scrollTop=0;
    const pending=(data.Pending?.length||0)+(state.Drafts?.length||0);
    for(const name of ['Thread','Pending','Rules','History','Workspace']){
      const btn=button(name==='Pending' && pending?`Pending · ${pending}`:name,()=>{tab=name;render();});
      btn.setAttribute('aria-pressed',name===tab);tabs.append(btn);
    }
    status.textContent=data.Paused?'Paused · In-flight operations may finish.':`#${Thread} · ${trustModes[data.Effective]} · Local only`;
    pause.textContent=data.Paused?'Resume automation':'Pause automation';
    pause.onclick=()=>load('trustPause',{Enabled:!data.Paused});
    if(tab==='Thread')threadPanel();
    if(tab==='Pending')pendingPanel();
    if(tab==='Workspace')workspacePanel();
    if(tab==='Rules')rulesPanel();
    if(tab==='History')historyPanel();
  }
  function threadPanel(){
    const current=data.Modes?.[Thread] || '', p=data.Policy;
    const modes=el('div','trustModes'), title=el('div','row');
    title.append(avatar(client),el('strong','',`Mira · ${harnessNames[client]} · #${Thread}`));
    body.append(title,text(`Workspace default: ${trustModes[p.Default]} · Maximum: ${trustModes[p.Ceiling]}`),modes);
    const info=el('div');
    for(const [key,description] of [['ask','Review each request'],['rules','Run matching rules'],['full','Temporary · one resource']]){
      const mode=button(trustModes[key],()=>{
        if(key!=='full')return load('trustMode',{Mode:key});
        info.replaceChildren();editor(info,true);
      });
      mode.append(el('small','',description));mode.setAttribute('aria-pressed',key===data.Effective);
      mode.disabled=key!=='ask' && (data.Paused || p.Ceiling==='ask' || key==='full' && p.Ceiling!=='full');modes.append(mode);
    }
    if(current)body.append(button('Use workspace default',()=>load('trustMode',{Mode:''}),'link'));
    const active=data.Rules?.find(g=>g.Tool==='full' && g.Thread===Thread);
    if(active)body.append(text(`${harnessNames[active.Client]} · ${active.Name} · ${active.Remaining} uses left · expires ${stamp(active.Expires)}`));
    body.append(text('Rules never add accounts, attach new destinations, merge PRs or change CLI permissions. Protected paths always require you. MCP calls, Python, handoffs and shared posts stay manual.'),info);
    info.append(button('Add a rule or simulate a request…',()=>{tab='Rules';render();},'primary'));
  }
  function editor(root,full){
    const v=data.Resources, harness=resourceSelect(Object.entries(harnessNames),client,'Harness');
    const targets=el('div'),options=el('div'),fields=el('div');
    if(full)root.append(text('Full access lets Mira use eligible operations on one selected resource, including writes if enabled. It replaces any current Full grant for this thread. Max 8 hours.'));
    root.append(trustField('Harness',harness),targets,options,fields);
    function selectResource(){
      targets.replaceChildren();options.replaceChildren();fields.replaceChildren();
      const items=(v.Visible?.[harness.value] || []).filter(x=>v.Selected?.[x.ID]);
      if(!items.length){targets.append(text('No selected resources for this harness. Attach one in Repos first.'));return;}
      const picker=resourceSelect(items.map(x=>[x.ID,`${x.Name} · ${x.Kind} · ${accessNames[x.Permission]}`]),items[0].ID,'Selected resource');
      targets.append(trustField('Selected resource',picker));
      function selectTool(){
        options.replaceChildren();
        const hint=items.find(x=>x.ID===picker.value), x={...v.Items.find(x=>x.ID===picker.value),Permission:hint.Permission};
        const tools=x.Kind==='github'?['github_repository','github_read_file','github_list_issues','github_list_prs','github_file_pr']:['local_read_file','local_list_files'];
        if(['git','worktree'].includes(x.Kind))tools.push('git_status','git_branch','git_log','git_diff');
        if(x.Kind==='worktree')tools.push('git_stage_file');
        const op=resourceSelect(tools.map(k=>[k,resourceActions[k]]),tools[0],'Operation');
        if(!full)options.append(trustField('Operation',op));
        function form(){
          fields.replaceChildren();
          const read=grantFields(fields,{resource:x,client:harness.value,tool:full?'full':op.value,reviewer:data.Policy.Reviewer,version:data.Version,thread:Thread});
          const args=Trust=>({Trust,Client:harness.value,ResourceEpoch:v.Epoch,Resource:{ID:x.ID}});
          const row=el('div','row'),result=el('p','note');result.setAttribute('role','status');
          const save=button(full?'Enable Full access':'Save rule',()=>{const scope=read();if(scope)return load('trustGrant',args(scope),'Rules');},'primary');
          save.disabled=data.Paused || data.Policy.Ceiling==='ask' || !full && ['git_stage_file','github_file_pr'].includes(op.value) && x.Permission!=='write';
          row.append(save);
          if(!full)row.append(button('What would happen?',async()=>{
            try{
              const scope=read(true),d=await send('trustPreview',args(scope));
              result.textContent=literal(`Saved policy · ${scope.Fallback?'example.md':scope.Pattern.replace('*','example')} · ${{ask:'Ask you',allow:'Automatic',peer:'Peer review',block:'Blocked'}[d.Action]} · ${d.Reason}`);
            }catch(e){result.textContent=literal(e.message);}
          }));
          fields.append(row,result);
          if(!full && data.Effective!=='rules')result.textContent='Select Approve for me on the Thread tab to use saved rules.';
          if(save.disabled)result.textContent='Check workspace limits, automation pause and resource write permission.';
        }
        op.onchange=form;form();
      }
      picker.onchange=selectTool;selectTool();
    }
    harness.onchange=selectResource;selectResource();
  }
  function rulesPanel(){
    const add=el('details','trustCard');add.append(el('summary','','New rule · What would happen?'));add.open=!data.Rules?.length;body.append(add);editor(add,false);
    body.append(text('Only selected resources qualify. Changing repository settings invalidates grants. Auto-reads configured in Repos are separate; Ask me pauses them too.'));
    for(const g of data.Rules||[]){
      const stale=!g.Remaining || Date.parse(g.Expires)<=Date.now() || g.Version!==data.Resources.Version || g.Thread===Thread && g.Epoch!==data.Resources.Epoch;
      const heading=el('div','row');heading.append(avatar(g.Client),el('strong','',`${g.Name} · ${resourceActions[g.Tool] || 'Full access'}`),button('Revoke',()=>load('trustRevoke',{Token:g.ID}),'danger end'));
      card(heading,el('div','',[stale?'Expired or inactive':g.Reviewer && g.Reviewer!==data.Policy.Reviewer?'Reviewer inactive':'',g.Fallback?'All unmatched eligible files':g.Pattern,g.Account,g.Branch,g.Reviewer && 'Reviewer: '+g.Reviewer].filter(Boolean).join(' · ')),
        el('small','',`${trustScopes[g.Scope]} ${g.Thread?'#'+g.Thread:''} · ${g.Remaining} uses left · ${stamp(g.Expires)}`),
        el('small','',`Results → Mira · ${harnessNames[g.Client]} · Rule ${g.ID} · Resource ${g.Resource}`));
    }
  }
  function pendingPanel(){
    const exit=()=>{dialog.close();if($('spaceDialog').open)$('spaceDialog').close();};
    for(const e of data.Pending||[]){
      const row=el('div','row');row.append(avatar(e.Client),el('strong','',`#${e.Thread} · ${resourceActions[e.Tool] || e.Tool}`),button('Review…',()=>{exit();return chat.reviewPending(e,WorkspaceID);},'end primary'));
      card(row,el('small','',[e.Name,harnessNames[e.Client],`Turn ${e.Turn}`].filter(Boolean).join(' · ')));
    }
    for(const d of state.Drafts||[]){
      const row=el('div','row');row.append(avatar(d.Agent),el('strong','',`#${d.Thread} · ${d.Kind} draft ${d.ID}`),button('Review draft…',()=>{exit();return openDraft(d.ID);},'end'));
      card(row);
    }
    if(!body.children.length)body.append(empty('Nothing waiting for approval in this workspace.'));
    body.append(button('Refresh',()=>load(),'link'));
  }
  function historyPanel(){
    body.append(text('Last 150 local decisions. No chat text, tool arguments, diffs or raw responses. Unknown outcomes are not retried.'));
    for(const e of data.History||[]){
      const row=el('div','row');row.append(avatar(e.Client),el('strong','',resourceActions[e.Tool] || e.Tool),el('small','end',stamp(e.At)));
      const entry=card(row,el('div','',[`#${e.Thread}`,e.Client,e.Name,e.Account,e.By,e.Outcome].filter(Boolean).join(' · ')));
      if(e.Receipt)entry.append(el('small','',e.Receipt));
    }
  }
  function workspacePanel(){
    const p=data.Policy, modes=Object.entries(trustModes),def=resourceSelect(modes.slice(0,2),p.Default,'Workspace default');
    const ceiling=resourceSelect(modes,p.Ceiling,'Maximum mode'),limit=trustInput(p.Limit,7);
    const reviewer=resourceSelect([['','No reviewer'],['claude','Claude Code'],['codex','Codex CLI']],p.Reviewer,'Independent reviewer');
    const patterns=el('textarea');patterns.rows=2;patterns.placeholder='e.g. finance/*.csv';patterns.value=(p.Protected||[]).join('\n');
    body.append(trustGrid(trustField('Workspace default',def),trustField('Maximum mode',ceiling)),
      trustGrid(trustField('Auto actions per reply (1–7)',limit),trustField('Optional peer reviewer',reviewer)),
      text('Peer review requires a separate rule and sharing consent. Changing reviewer suspends existing peer rules until you restore that reviewer or revoke the rules. Lowering the ceiling removes Full grants.'),
      trustField('Additional human-only files · one path or pattern per line',patterns),
      text('Built-in protections for legal, CI, deployment and permissions remain on.'),el('h2','','Block capabilities in Desktop'));
    const names={writes:'Repository and worktree writes',web:'Live web search',python:'Sandboxed Python',mcp:'All MCP calls',publish:'All shared publication',handoff:'Publish handoffs',dispatch:'Run a handoff',workflow:'Create workflows',...data.MCP};
    const blocked=new Set(p.Blocked||[]);
    for(const key of new Set([...Object.keys(names),...blocked])){
      const field=trustChoice(names[key] || key,blocked.has(key));
      field.box.onchange=()=>field.box.checked?blocked.add(key):blocked.delete(key);body.append(field.row);
    }
    body.append(button('Save workspace permissions',()=>{
      if(!limit.reportValidity())return;
      const Policy={Default:def.value,Ceiling:ceiling.value,Limit:+limit.value,Reviewer:reviewer.value,Protected:patterns.value.split('\n').map(x=>x.trim()).filter(Boolean),Blocked:[...blocked]};
      return load('trustPolicy',{Trust:{Version:data.Version,Policy}});
    },'primary'));
    const future=resourceSelect(modes.slice(0,2),data.Global,'New workspace default');
    card(trustField('Default for future workspaces only',future),button('Set default',()=>load('trustGlobal',{Mode:future.value})));
  }
  pause.hidden=true;
  dialog.showModal();await load();pause.hidden=!data;
}
