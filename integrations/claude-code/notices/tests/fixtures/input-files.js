// The text a session gets for an owner input with files. Go's test
// (TestInputTextFixture) builds given from the other fields; the plugin's test
// reads the owner's text and the files' line back from it. JSON after the
// export line.
export default {
 "until": "2027-01-07",
 "cases": [
  {
   "name": "a picture from the phone",
   "device": "iPhone",
   "id": "inp_3fa9c1d23fa9c1d23fa9c1d23fa9c1d2",
   "text": "Two sentences.\nLike this.",
   "files": [
    {
     "name": "photo-1.png",
     "size": 825000,
     "path": "/Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/photo-1.png"
    }
   ],
   "given": "[From the user, iPhone · 1 file · 3fa9c1d2]\n\nTwo sentences.\nLike this.\n\nFiles (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/photo-1.png (825 KB)",
   "line": [
    "photo-1.png · 825 KB"
   ]
  },
  {
   "name": "several files, names with brackets and spaces",
   "device": "",
   "id": "",
   "text": "look",
   "files": [
    {
     "name": "a (1 KB).png",
     "size": 12,
     "path": "/Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/a (1 KB).png"
    },
    {
     "name": "build log, 2.txt",
     "size": 2100000,
     "path": "/Users/u/.cuejack/files/in/0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f/build log, 2.txt"
    }
   ],
   "given": "[From the user · 2 files]\n\nlook\n\nFiles (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/a (1 KB).png (12 bytes)\n- /Users/u/.cuejack/files/in/0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f/build log, 2.txt (2.1 MB)",
   "line": [
    "a (1 KB).png · 12 bytes",
    "build log, 2.txt · 2.1 MB"
   ]
  },
  {
   "name": "files alone",
   "device": "",
   "id": "",
   "text": "",
   "files": [
    {
     "name": "a.png",
     "size": 5,
     "path": "/Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/a.png"
    }
   ],
   "given": "[From the user · 1 file]\n\nFiles (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/a.png (5 bytes)",
   "line": [
    "a.png · 5 bytes"
   ]
  },
  {
   "name": "a similar text of the owner before the block",
   "device": "",
   "id": "",
   "text": "Files (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/old.png (1 KB)\n\nWhat is this?",
   "files": [
    {
     "name": "a.png",
     "size": 5,
     "path": "/Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/a.png"
    }
   ],
   "given": "[From the user · 1 file]\n\nFiles (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/old.png (1 KB)\n\nWhat is this?\n\nFiles (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/a.png (5 bytes)",
   "line": [
    "a.png · 5 bytes"
   ]
  },
  {
   "name": "a pasted block, with an upload",
   "device": "",
   "id": "",
   "text": "Files (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/old.png (1 KB)",
   "files": [
    {
     "name": "a.png",
     "size": 5,
     "path": "/Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/a.png"
    }
   ],
   "given": "[From the user · 1 file]\n\nFiles (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/old.png (1 KB)\n\nFiles (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/a.png (5 bytes)",
   "line": [
    "a.png · 5 bytes"
   ]
  },
  {
   "name": "a similar text in the middle, no files",
   "device": "",
   "id": "",
   "text": "Files (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/old.png (1 KB)\n\nWhat is this?",
   "files": [],
   "given": "[From the user]\n\nFiles (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/old.png (1 KB)\n\nWhat is this?",
   "line": []
  },
  {
   "name": "the owner's own list at the end, no files",
   "device": "",
   "id": "",
   "text": "Files (read-only, kept until 2027-01-07):\n- notes.txt (5 bytes)",
   "files": [],
   "given": "[From the user]\n\nFiles (read-only, kept until 2027-01-07):\n- notes.txt (5 bytes)",
   "line": []
  },
  {
   "name": "the same pasted block alone, no upload",
   "device": "",
   "id": "",
   "text": "Files (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/old.png (1 KB)",
   "files": [],
   "line": [],
   "given": "[From the user]\n\nFiles (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/old.png (1 KB)"
  },
  {
   "name": "the same pasted block after a question, no upload",
   "device": "",
   "id": "",
   "text": "Why was this file sent?\n\nFiles (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/old.png (1 KB)",
   "files": [],
   "line": [],
   "given": "[From the user]\n\nWhy was this file sent?\n\nFiles (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/old.png (1 KB)"
  },
  {
   "name": "names that differ only in their spaces",
   "device": "",
   "id": "",
   "text": "",
   "files": [
    {
     "name": "a  b.png",
     "size": 12,
     "path": "/Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/a  b.png"
    },
    {
     "name": "a b.png",
     "size": 12,
     "path": "/Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/a b.png"
    },
    {
     "name": "  ",
     "size": 12,
     "path": "/Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/  "
    }
   ],
   "line": [
    "a  b.png · 12 bytes",
    "a b.png · 12 bytes",
    "   · 12 bytes"
   ],
   "given": "[From the user · 3 files]\n\nFiles (read-only, kept until 2027-01-07):\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/a  b.png (12 bytes)\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/a b.png (12 bytes)\n- /Users/u/.cuejack/files/in/abababababababababababababababababababababababababababababababab/   (12 bytes)"
  }
 ]
}
