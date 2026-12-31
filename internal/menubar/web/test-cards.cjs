// A card's value as the presentation decides it (internal/ownerview/card.go, TestCardOfFacts), for a test that changes a
// model: the card c with another face.
const LOOKS={approval:['needs',0],question:['needs',1],uncertain:['needs',2],fail:['fail',3],nogo:['done',4],back:['stall',5],go:['done',6],ok:['done',7],ask:['caller',8],query:['caller',9],silent:['live',10],working:['live',11],resting:['rest',14],queued:['rest',16],canceled:['canceled',17],ended:['ended',18]};
exports.withFace=(c,face)=>{const {silent,...rest}=c||{},[state,urgency]=LOOKS[face];delete rest.result;const result={nogo:'NOGO',go:'GO',ok:'Succeeded',fail:'Failed'}[face];return {...rest,...(result?{result}:{}),face:face==='ended'?'resting':face,state,urgency,label:face};};
// What a task waits for, as the presentation gives it (TaskNeed): whom = owner, caller or unknown.
const NEEDS={approval:['Approval','needs approval','Review','approval','ask'],question:['Question','needs an answer','Answer','question','query'],resolve:['Status unknown','status unknown','Resolve','uncertain']};
exports.needFor=(kind,id,line='',whom='owner',card={})=>{const [word,asks,action,face,quiet]=NEEDS[kind];return {card:exports.withFace(card,whom==='owner'?face:whom==='caller'?quiet:'resting'),for:whom,kind,id,word,asks,line,action};};
