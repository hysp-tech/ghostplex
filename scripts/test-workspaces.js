// Run by test-artifacts.swift against the bundled WebKit UI with a local fake bridge.
async function testWorkspaces(check) {
  const items = [{ID:'left',Name:'Notes',Version:1,Harness:'claude',Memory:'Reviewed note',Folder:''},
    {ID:'right',Name:'Design',Version:4,Harness:'cursor',Folder:''}];
  const turns = [{ID:1,Question:'Example',Answer:'```html\n<h1>Demo</h1>\n```',Harness:'claude',State:'completed'}];
  let resources={Epoch:'e1',Policy:'review',Selected:{},AutoReads:{},Visible:{claude:null,codex:null,cursor:null},Accounts:[],Items:[{ID:'r1',Kind:'github',Name:'team/web',Permission:'read',Pinned:false,Account:'',Branch:'',Role:'',Health:'Public'}]};
  let pending, cached, runs=0, checks=0, tokenPage=false, cliChecks=0, cliApplied=false;
  let remoteOnly=false, cloneView, canContinuePR=true, writes=0;
  const view = id => ({WorkspaceID:id,Project:items.find(w=>w.ID===id).Name,Workspaces:items.map(w=>w.ID===id?{...w}:{...w,Memory:'',Instructions:''}),
    Inbox:{Filter:'',New:0},Thread:moved?.Destination===id?moved.NewThread:'main',
    Threads:[...(moved?.Destination===id?[{Name:moved.NewThread,Head:0,Seen:0}]:[]),{Name:'main',Description:'',Head:0,Seen:0},{Name:'other',Head:0,Seen:0}],Pending:0,
    Conversation:{Resources:id==='left'?resources:null,PendingResource:pending,CanContinueResult:!!cached,Turns:id==='left'?[...turns]:[],Paths:{codex:'codex',claude:'claude',cursor:'cursor-agent'},Models:{},Pin:'',Included:0}});
  let active='left', preview, saved, sent, moved;
  let savedGrant, simulated, paused=false;
  call = async (action,args)=>{
    if(action==='trustCenter')return {Version:2,Policy:{Default:'rules',Ceiling:'full',Limit:4,Reviewer:'codex'},Effective:paused?'ask':'rules',Resources:resources,Global:'rules',Paused:paused};
    if(action==='trustPreview'){simulated=args;return {Action:'ask',Reason:'No matching active grant'};}
    if(action==='trustGrant'){savedGrant=args;return;}
    if(action==='trustPause'){paused=args.Enabled;return;}
    if (action==='switchWorkspace') {active=args.Destination;return view(active);}
    if (action==='snapshot') return view(active);
    if (action==='resources') return cloneView || resources;
    if (action==='githubTokenPage') {tokenPage=true;return;}
    if (action==='githubConnect') {
      check(args.Token==='mock-token','token sent only to connection action');
      return {ID:'account-1234',Login:'designer'};
    }
    if(action==='resourceGHCheck'){
      cliChecks++;
      check(args.Thread==='main' && args.ResourceEpoch==='e1','CLI check uses current workspace scope');
      if(!args.Resource.Name)return {Login:'designer',Names:['Team/Web']};
      check(args.Resource.Name==='Team/Web','selected exact repository');
      return {Name:'Team/Web',Login:'designer',Token:'review-gh',Default:'master',Folder:remoteOnly?'':'/local/Web',LocalBranch:'topic',LocalPermission:'read',Previous:'Anonymous',Visibility:'private',Permission:'read'};
    }
    if(action==='resourceGHApply'){
      check(args.Token==='review-gh' && args.Enabled===!remoteOnly && !args.Resource && args.Thread==='main','approval sends only review handle and optional local selection');
      cliApplied=true;
      const repo={...resources.Items[0],Account:'gh:123:abcd'};
      if(remoteOnly)return {...resources,Epoch:'attached',Items:[repo],Selected:{r1:'thread'}};
      return {...resources,Items:[{...repo,CheckoutID:'r2'},{ID:'r2',Folder:'/local/Web'}],Selected:{r1:'thread',r2:'thread'}};
    }
    if(action==='resourceClone'){
      check(args.ResourceEpoch==='attached' && args.Resource.ID==='r1','clone uses approved remote and updated epoch');
      cloneView={...resources,Epoch:'cloned',Items:[{...resources.Items[0],Account:'gh:123:abcd',CheckoutID:'r2'},{ID:'r2',Folder:'/managed/Web'}],Selected:{r1:'thread'}};return;
    }
    if(action==='resourceSelect' && cloneView){
      check(args.ResourceEpoch==='cloned' && args.Resource.ID==='r2' && args.Mode==='thread','attach uses newly linked local ID');
      cloneView={...cloneView,Epoch:'attachedLocal',Selected:{r1:'thread',r2:'thread'}};return;
    }
    if (action==='resourceInspect') {
      check(args.Resource.ID==='r1','check requested repository');
      if(++checks===2)throw Error('GitHub returned HTTP 404.');
      return JSON.stringify({full_name:'team/web',visibility:'public',default_branch:'main',description:'<button>untrusted</button>'});
    }
    if (action==='resourceSelect') {
      check(args.ResourceEpoch==='e1' && args.Mode==='thread' && args.Resource.ID==='r1' && args.Thread==='main','select a repository in the current scope');
      const visible=[resources.Items[0]];
      resources={...resources,Epoch:'e2',Selected:{r1:'thread'},Visible:{codex:visible,claude:visible,cursor:visible}};return;
    }
    if (action==='resourceAutoReads') {
      check(args.ResourceEpoch==='e2' && args.Client==='claude' && args.Enabled && args.Resource.ID==='r1' && args.Thread==='main','authorize only this resource for Claude in main');
      resources={...resources,Epoch:'e3',AutoReads:{r1:'claude'},Visible:{...resources.Visible,claude:[{...resources.Items[0],AutoRead:true}]}};return;
    }
    if (action==='resourceReview' && cached)return {Name:'team/web',Op:cached,Output:'<button>inert</button>',Token:'cached',Cached:true,CanAnswer:true};
    if (action==='resourceReview' && pending?.tool==='github_file_pr'){
      const previewOnly=!resources.Items[0].Account;
      return {Name:'team/web',Destination:'https://github.com/team/web',Permission:previewOnly?'propose':'write',Write:true,PreviewOnly:previewOnly,Op:pending,
        FilePR:{Head:'ghostplex/test',Base:'main',Commit:'abc',Mode:'100644',Before:'Original\n'.repeat(200)},Token:'file',CanAnswer:!previewOnly && canContinuePR,PauseReason:'Reply expired.'};
    }
    if (action==='resourceReview') return {Remember:true,TrustVersion:2,Name:'team/web',Destination:'https://github.com/team/web',Permission:'read',Op:pending,Token:'review',CanAnswer:true};
    if (action==='resourceRun' && args.Token==='file'){
      check(args.Answer && args.Mode==='once' && !args.Text,'approve exact write and continue');writes++;pending=null;
      turns[0]={...turns[0],Answer:'Done',Activity:[{Kind:'resource:Draft PR #42: https://github.com/team/web/pull/42',MS:0}]};return {Continuing:true,Epoch:'e2'};
    }
    if (action==='resourceRun' && args.Token==='cached'){
      check(args.Answer && args.Mode==='continue' && !args.Text,'share preview by token only');cached=null;turns[0]={...turns[0],ResourceOutcome:'',Answer:'Preview received'};return {Continuing:true,Epoch:'e2'};
    }
    if (action==='resourceRun') {
      check(args.ResourceEpoch==='e2' && args.Token==='review' && args.Mode==='once','scoped read approval');
      if (args.Answer)check(args.Trust?.Scope==='task' && args.Trust.Consent && args.Trust.Minutes===10,'consent for the current reply only');
      else check(!args.Trust,'view locally never saves rules');
      runs++;cached=args.Answer?null:pending;pending=null;
      if(cached)turns[0]={...turns[0],ResourceOutcome:'Completed · github_list_prs · team/web'};
      if(args.Answer){turns[0]={...turns[0],Answer:'**main** · 3b88436',Activity:[{Kind:'resource:Reviewed read · github_repository · team/web',MS:10}]};return {Continuing:true,Epoch:'e2'};}
      return {Output:'<button>inert</button>',Epoch:'e2',DeliveryToken:'cached'};
    }
    if (action==='chatPanel') return;
    if (action==='chatPreview') {preview=args;return 'Preview';}
    if (action==='chatSend') {sent=args;return;}
    if (action==='searchWorkspace') return {other:true};
    if (action==='createWorkspace') {saved=args;items.push({...args.Workspace,ID:'created',Version:1});return 'created';}
    if (action==='readWorkspace') return {...items.find(w=>w.ID===args.Destination)};
    if (action==='editWorkspace') {
      const w=items.find(w=>w.ID===args.Destination);
      check(w.Version===args.WorkspaceVersion,'workspace edit version');
      Object.assign(w,args.Workspace,{Version:w.Version+1}); return;
    }
    if (action==='transferChat') {moved=args;return;}
    throw Error('Unexpected '+action);
  };
  const row = id => document.querySelector(`[data-space="${id}"] button`);
  state=undefined; thread='main'; page='chat'; await refresh(true);
  check($('repoChips').textContent.includes('Mira sees no resources') && $('chatRepos').textContent==='Repos 0','no access before attachment');
  check(githubIntent('access to which GitHub repo')==='' && githubIntent('Can you access hysp-tech/RSI?')==='hysp-tech/RSI' && githubIntent('/github Team/Web')==='Team/Web' && githubIntent('Explain the GitHub API')===null,'GitHub access intents');
  check(githubIntent('open src/main.go')===null && githubIntent('check docs/setup.md')===null && githubIntent('Can you access Team/Web? Explain it.')===null,'file and general requests stay in chat');
  $('chatInput').value='Which GitHub repositories can I access?';$('chatInput').oninput();
  check($('chatSend').textContent==='Review GitHub…','clearly local action');
  await $('chatSend').onclick();
  check($('ghAccess').open && !cliChecks && !sent,'no CLI call or provider send before explicit check');
  await $('ghBody').querySelector('button').onclick();
  await $('ghBody').querySelector('.ghList button').onclick();
  const local=$('ghBody').querySelector('input[type=checkbox]');
  check(cliChecks===2 && !cliApplied && !local.checked && $('ghBody').textContent.includes('/local/Web') && $('ghBody').textContent.includes('master'),'report before approval with optional local access');
  local.checked=true;await $('ghActions').querySelector('button').onclick();
  check(cliApplied && !$('chatInput').value && !sent && $('ghBody').textContent.includes('Connected to #main'),'approval is local only');
  check($('ghBody').textContent.includes('Linked checkout · attached to #main') && !$('ghBody').querySelector('input'),'success reports effective selection');
  $('ghClose').click();await new Promise(resolve=>setTimeout(resolve,30));
  remoteOnly=true;
  githubAccessDialog('left','main','e1','Team/Web',()=>{});
  await $('ghBody').querySelector('button').onclick();
  await $('ghActions').querySelector('button').onclick();
  check(!cloneView && $('ghBody').textContent.includes('Clone locally'),'connection alone never clones');
  await $('ghBody').querySelector('button').onclick();
  check($('ghBody').textContent.includes('/managed/Web') && $('ghBody').textContent.includes('not attached') && !cloneView.Selected.r2,'clone not auto-selected');
  await $('ghBody').querySelector('button').onclick();
  check($('ghBody').textContent.includes('Linked checkout · attached to #main') && !sent,'explicitly attach cloned checkout');
  $('ghClose').click();await new Promise(resolve=>setTimeout(resolve,30));
  cloneView=undefined;
  await $('chatRepos').onclick();
  check($('resourceDialog').open && $('resourceBody').textContent.includes('team/web'),'repository selector');
  $('resourceMode').click();
  const body=$('resourceBody'), findButton=text=>[...body.querySelectorAll('button')].find(b=>b.textContent===text);
  check(body.querySelector('.githubAccounts button').offsetWidth && body.textContent.includes('Not selected in #main'),'visible account connection and thread status');
  await findButton('Check access').onclick();
  check(body.querySelector('.repoOK') && body.textContent.includes('team/web · public') && body.textContent.includes('Default branch: main') && !body.querySelector('.resourceHealth button'),'metadata access check and inert details');
  $('resourceMode').click();
  check(body.querySelector('.repoOK') && !body.querySelector('.resourceRow input').checked,'access check survives navigation without selection');
  $('resourceMode').click();
  await findButton('Check access').onclick();
  check(!body.querySelector('.repoOK') && body.textContent.includes('HTTP 404') && !body.textContent.includes('Default branch: main'),'failed check replaces success');
  findButton('Choose GitHub account…').click();
  check(document.activeElement===body.querySelector('.resourceRow .githubPicker') && !resources.Selected.r1,'failed check opens the repository account picker without attaching');
  check(findButton('Link existing folder…') && findButton('Clone locally') && body.textContent.includes('Attach to newly created threads'),'checkout options and new thread defaults');
  const field=body.querySelector('.resourceRow .githubPicker');
  findButton('Choose GitHub account…').click();
  check(field.isConnected && document.activeElement===field,'account shortcut preserves open editor');
  body.querySelector('.resourceRow .githubField button').click();
  check($('githubDialog').open && $('githubToken').type==='password' && $('githubConnect').disabled,'connect from editor');
  await $('githubCreateToken').onclick();
  check(tokenPage,'token setup link');
  $('githubToken').value='mock-token';$('githubToken').oninput();await $('githubConnect').onclick();
  check(!$('githubDialog').open && !$('githubToken').value && field.value==='account-1234' && body.textContent.includes('@designer') && !resources.Items[0].Account,'account suggested but not saved automatically');
  $('resourceMode').click();
  const repo=$('resourceBody').querySelector('.resourceRow input[type=checkbox]');
  repo.checked=true;await repo.onchange();$('resourceClose').click();
  await new Promise(resolve=>setTimeout(resolve,30));
  check($('chatRepos').textContent==='Repos 1' && $('repoChips').textContent.includes('team/web'),'show selected repository');
  await $('chatTrust').onclick();
  const trustBody=$('trustBody'), trustButton=label=>[...$('trustDialog').querySelectorAll('button')].find(b=>b.textContent===label);
  check($('trustDialog').open && trustBody.textContent.includes('Full access'),'thread trust modes');
  await $('trustPause').onclick();check(paused && $('trustStatus').textContent.includes('Paused'),'pause automation');
  await $('trustPause').onclick();check(!paused,'resume automation');
  trustButton('Rules').click();
  await trustButton('What would happen?').onclick();
  check(!savedGrant && simulated.Client==='claude' && simulated.Resource.ID==='r1' && trustBody.textContent.includes('Ask you'),'simulation without saving');
  await trustButton('Save rule').onclick();check(!savedGrant && trustBody.textContent.includes('Confirm the scope'),'no implicit consent');
  trustBody.querySelector('input[type=checkbox]').click();await trustButton('Save rule').onclick();
  check(savedGrant?.Trust?.Scope==='thread' && savedGrant.Trust.Version===2 && savedGrant.Trust.Tool==='github_repository' && savedGrant.ResourceEpoch==='e2','narrow scoped rule');
  trustButton('Thread').click();trustBody.querySelector('.trustModes button:last-child').click();
  const fullScope=trustBody.querySelector('[aria-label="Approval scope"]');
  check(fullScope.options.length===1 && fullScope.value==='thread' && trustBody.querySelector('input[type=number]').max==='480','full access only for this thread, capped at eight hours');
  trustBody.querySelector('input[type=checkbox]').click();await trustButton('Enable Full access').onclick();
  check(savedGrant.Trust.Tool==='full' && savedGrant.Trust.Minutes===15 && savedGrant.Trust.Uses===3 && savedGrant.Resource.ID==='r1','explicit short full grant');
  const operation=trustBody.querySelector('[aria-label="Operation"]');operation.value='github_file_pr';operation.onchange();
  const [peer,fallback,consent]=trustBody.querySelectorAll('input[type=checkbox]');
  check(!peer.checked && fallback.parentElement.hidden && !consent.checked && trustButton('Save rule').disabled,'peer sharing opt-in and no grant on read-only PRs');
  peer.click();consent.click();fallback.click();
  check(!fallback.parentElement.hidden && !consent.checked && trustBody.textContent.includes('All unmatched eligible files'),'changing peer scope requires new consent');
  trustButton('Workspace').click();check(trustBody.textContent.includes('Maximum mode'),'workspace limits');
  $('trustClose').click();await new Promise(resolve=>setTimeout(resolve,30));
  const savedTurn=turns[0];
  pending={tool:'github_list_prs',id:'r1',reason:'Check reviews'};await refresh(true);
  await $('chatTurns').querySelector('.mcpRequest button').onclick();
  check($('repoReview').open && runs===0,'review before read');
  await [...$('repoActions').children].find(b=>b.textContent==='View locally').onclick();
  check(runs===1 && !$('repoBody').querySelector('button') && !$('chatInput').value && !sent,'inert local result, never auto-sent');
  check($('repoActions').lastChild.textContent==='Send result & continue','local preview can resume');
  [...$('repoActions').children].find(b=>b.textContent==='Add to message').click();await new Promise(resolve=>setTimeout(resolve,30));
  check($('chatInput').value.includes('inert') && !sent,'explicit result insertion');
  $('chatInput').value='';$('chatInput').oninput();
  await [...$('chatTurns').querySelectorAll('button')].find(b=>b.textContent==='Review result…').onclick();
  check($('repoActions').lastChild.textContent==='Send result & continue' && !$('repoBody').querySelector('button'),'reopen inert preview');
  await $('repoActions').lastChild.onclick();await new Promise(resolve=>setTimeout(resolve,30));
  check(runs===1 && !sent && $('chatTurns').textContent.includes('Preview received'),'resume cached preview without a second read');
  pending={tool:'github_repository',id:'r1',reason:'Check the current hash'};await refresh(true);
  $('chatInput').value='Not ready to send';$('chatInput').oninput();
  await $('chatTurns').querySelector('.mcpRequest button').onclick();
  check($('repoBody').textContent.includes('Claude Code') && $('repoActions').lastChild.textContent==='Allow & continue','review names the original provider');
  const remember=$('repoBody').querySelector('select[aria-label="Approval scope"]');
  check(remember.value==='' && !savedGrant.Trust.Reviewer,'approve once by default');
  remember.value='task';remember.onchange();await $('repoActions').lastChild.onclick();
  check(runs===1,'missing inline consent stops execution');
  $('repoBody').querySelector('.trustCard input[type=checkbox]').click();
  await $('repoActions').lastChild.onclick();await new Promise(resolve=>setTimeout(resolve,30));
  check(runs===2 && !$('repoReview').open && !sent && $('chatInput').value==='Not ready to send','answer in original turn without sending the draft');
  check($('chatTurns').textContent.includes('3b88436') && $('chatTurns').querySelector('.toolTimeline') && !$('chatTurns').querySelector('.mcpRequest'),'final answer with activity, no second request');
  const originalRepo=resources.Items[0];
  resources.Items[0]={...originalRepo,Permission:'write'};
  pending={tool:'github_file_pr',id:'r1',path:'LICENSE',content:'<button>changed</button>',title:'Update',body:'Draft',reason:'Update file'};await refresh(true);
  const proposal=()=>$('chatTurns').querySelector('.prProposal');
  const closeReview=async()=>{$('repoReview').close();await new Promise(resolve=>setTimeout(resolve,30));};
  check(proposal().textContent.includes('Preview only') && proposal().textContent.includes('Write with review'),'anonymous preview explains missing access');
  await proposal().querySelector('button').onclick();
  check(!$('repoActions').querySelector('.primary') && $('repoActions').textContent.includes('connected GitHub account'),'no approval for preview only');
  await closeReview();
  resources.Items[0]={...originalRepo,Permission:'write',Account:'account-1234'};
  pending={...pending,title:'Update the license'};canContinuePR=false;await refresh(true);
  check(['Awaiting your approval','not created yet','team/web','LICENSE','Review draft PR…'].every(s=>proposal().textContent.includes(s)),'pending PR shows destination and next step');
  await proposal().querySelector('button').onclick();
  check($('repoActions').lastChild.textContent==='Create draft PR' && $('repoActions').textContent.includes('still create'),'expired reply can still create a PR locally reviewed');
  await closeReview();
  check(writes===0 && proposal(),'closing preview leaves the PR pending');
  canContinuePR=true;await proposal().querySelector('button').onclick();
  check($('repoBody').textContent.includes('ghostplex/test → main') && $('repoBody').textContent.includes('Original') && !$('repoBody').querySelector('button'),'inert exact change preview');
  const receiptChoice=$('repoActions').querySelector('input[type=checkbox]');
  check($('repoBody').scrollHeight>$('repoBody').clientHeight && $('repoBody').scrollTop===0 && receiptChoice.checked && $('repoActions').lastChild.getBoundingClientRect().bottom<=innerHeight,'long preview starts at top with visible approval and receipt controls');
  receiptChoice.click();check($('repoActions').lastChild.textContent==='Create draft PR','receipt sharing is optional');receiptChoice.click();
  check(writes===0 && $('repoActions').lastChild.textContent==='Create draft PR & continue','one explicit write approval');
  await $('repoActions').lastChild.onclick();await new Promise(resolve=>setTimeout(resolve,30));
  check(writes===1 && !proposal() && $('chatTurns').textContent.includes('Draft PR #42 created') && $('chatTurns').textContent.includes('Copy PR link') && $('chatInput').value==='Not ready to send' && !sent,'confirmed PR receipt without sending draft');
  resources.Items[0]=originalRepo;
  $('chatInput').value='';$('chatInput').oninput();turns[0]=savedTurn;await refresh(true);
  check(row('left') && !$('spaceThreads').hidden && !$('addWorkspace').disabled,'active workspace tree');
  row('left').click(); check($('spaceThreads').hidden,'collapse active'); row('left').click();
  $('chatTurns').querySelector('.openArtifact').click();
  check(!$('studio').hidden,'first space has preview');
  $('chatInput').value='Only in Notes'; $('chatInput').oninput();
  $('includeMemory').checked=true;
  await $('chatPreview').onclick(); $('chatClose').click();
  check(preview.WorkspaceVersion===1 && preview.IncludeMemory && preview.ResourceEpoch==='e2','explicit note and repository preview');
  await $('chatRepos').onclick();
  const grant=body.querySelector('.resourceInfo input[type=checkbox]');
  check(grant && !grant.checked && body.textContent.includes('Automatic reads · Claude Code'),'manual read by default');
  grant.checked=true;await grant.onchange();$('resourceClose').click();
  await new Promise(resolve=>setTimeout(resolve,30));
  check($('repoChips').textContent.includes('team/web · auto reads'),'automatic read grant shown');
  $('chatCodex').click();
  check($('repoChips').textContent.includes('team/web · selected'),'no grant inherited on switch');
  $('chatInput').value='';$('chatInput').oninput();
  const tree={ID:'task',Kind:'worktree',Name:'web · demo',Branch:'ghostplex/codex/demo-x',Agent:'codex',OwnerThread:'main',Permission:'read'};
  resources={...resources,Epoch:'e4',Items:[...resources.Items,tree],Selected:{...resources.Selected,task:'thread'},Visible:{...resources.Visible,codex:[...resources.Visible.codex,tree]}};
  await refresh(true);
  check(!$('worktreeRoute').hidden && !$('taskTree').value,'attached worktree does not imply execution');
  $('taskTree').value='task';$('taskTree').onchange();
  await $('chatPreview').onclick();$('chatClose').click();
  check(preview.Worktree==='task' && $('treeNotice').textContent.includes('extra calls'),'explicit worktree preview');
  $('chatClaude').click();
  check($('worktreeRoute').hidden && $('repoChips').textContent.includes('Transfer worktree') && !$('repoChips').textContent.includes('demo'),'handoff required on switch');
  $('chatCodex').click();
  check(!$('taskTree').value,'route reset on harness switch');
  $('chatInput').value='Only in Notes';$('chatInput').oninput();
  await row('right').onclick();
  check(state.WorkspaceID==='right' && !$('chatInput').value && $('studio').hidden && !$('includeMemory').checked && $('memoryChoice').hidden,'same thread ID isolation');
  check($('chatCursor').getAttribute('aria-pressed')==='true','workspace harness');
  $('spaceSearch').value='unusual';$('spaceSearch').oninput();
  await new Promise(resolve=>setTimeout(resolve,300));
  check(document.querySelector('[data-thread="main"]').hidden && !document.querySelector('[data-thread="other"]').hidden,'local message search');
  await row('left').onclick();
  check($('chatInput').value==='Only in Notes' && !$('includeMemory').checked && !$('spaceSearch').value,'restore draft but not memory consent');
  $('includeMemory').checked=true; await $('chatSend').onclick();
  check(sent.IncludeMemory && !$('includeMemory').checked,'one-reply consent');
  $('addWorkspace').click(); check($('spaceDialog').open && $('saveSpace').disabled,'create workspace');
  $('spaceName').value='New'; $('spaceName').dispatchEvent(new Event('input',{bubbles:true}));
  await $('saveSpace').onclick();
  check(saved.Workspace.Name==='New' && !saved.Token && !saved.Workspace.Memory && active==='created' && state.WorkspaceID==='created','name only creation');
  await document.querySelector('[data-space="left"] .moreSpace').onclick();
  check($('spaceMemory').value==='Reviewed note','load inactive notes before editing');
  $('spaceName').value='Renamed'; await $('saveSpace').onclick();
  check(items[0].Name==='Renamed' && items[0].Memory==='Reviewed note' && active==='created','inactive rename preserves notes');
  await row('left').onclick();
  [...$('chatTurns').querySelectorAll('button')].find(b=>b.textContent.startsWith('Save to memory')).click();
  check($('spaceMemory').value.startsWith('Reviewed note') && $('spaceMemory').value.includes('Demo'),'review memory excerpt');
  $('cancelSpace').click();
  document.querySelector('[data-thread="main"]').dispatchEvent(new MouseEvent('contextmenu',{bubbles:true,cancelable:true,clientX:80,clientY:100}));
  const actions=[...$('threadMenu').querySelectorAll('button')];
  check(actions.some(b=>b.textContent.startsWith('Duplicate private chat')),'duplicate on thread menu');
  actions.find(b=>b.textContent.startsWith('Move private chat')).click();
  await new Promise(resolve=>setTimeout(resolve,20));
  check($('transferDialog').open && $('transferSpace').value==='right' && ![...$('transferSpace').options].some(o=>o.value==='left'),'move excludes current workspace');
  $('transferName').value='Design copy'; $('transferName').oninput(); await $('saveTransfer').onclick();
  check(moved?.Mode==='move' && moved.Thread==='main' && moved.Base===1 && moved.NewThread==='design-copy','move reviewed private chat');
  check(active==='right' && state.Thread==='design-copy' && thread==='design-copy','open transferred chat');
}
