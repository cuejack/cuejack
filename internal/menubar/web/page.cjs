// The page as the menu bar loads it, for the browser checks: index.html with its font inside (withFont, web.go).
// module.exports is the address of a temporary file, which goes when the check ends.
const fs=require('node:fs'),os=require('node:os'),path=require('node:path'),assert=require('node:assert/strict'),{pathToFileURL}=require('node:url');
const name=/url\("([^":]+\.ttf)"\)/,html=fs.readFileSync(path.join(__dirname,'index.html'),'utf8'),font=html.match(name);
assert.ok(font,'index.html names its font');
exports.html=html.replace(name,()=>`url("data:font/ttf;base64,${fs.readFileSync(path.join(__dirname,font[1])).toString('base64')}")`);
// The answer of the menu bar to the page's action song (SongScript, web.go), for the checks that have Chinese names.
exports.song=()=>`window.cuejackSong("${fs.readFileSync(path.join(__dirname,'CuejackSongSC-Black.ttf')).toString('base64')}")`;
const dir=fs.mkdtempSync(path.join(os.tmpdir(),'cuejack-page.')),file=path.join(dir,'index.html');
fs.writeFileSync(file,exports.html);process.on('exit',()=>fs.rmSync(dir,{recursive:true,force:true}));
exports.url=pathToFileURL(file).href;
