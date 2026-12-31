// The transcript end classification table that the Go reader's test
// (TestEndClassificationTable) and the Mod's test both check. JSON after
// the export line.
export default {
 "session": "s1",
 "cases": [
  {
   "name": "a user row",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n",
   "want": "ordinary"
  },
  {
   "name": "an assistant row",
   "text": "{\"type\": \"assistant\", \"sessionId\": \"s1\"}\n",
   "want": "ordinary"
  },
  {
   "name": "a marker after a user row",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": \"s1\", \"continuedInSessionId\": \"child\"}\n",
   "want": "continued",
   "next": "child"
  },
  {
   "name": "metadata after a marker",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": \"s1\", \"continuedInSessionId\": \"child\"}\n{\"type\": \"custom-title\", \"sessionId\": \"s1\", \"customTitle\": \"name\"}\n",
   "want": "continued",
   "next": "child"
  },
  {
   "name": "a user row after a marker",
   "text": "{\"type\": \"continued-in\", \"sessionId\": \"s1\", \"continuedInSessionId\": \"child\"}\n{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n",
   "want": "ordinary"
  },
  {
   "name": "only another session's marker",
   "text": "{\"type\": \"continued-in\", \"sessionId\": \"other\", \"continuedInSessionId\": \"child\"}\n",
   "want": "unknown"
  },
  {
   "name": "another session's marker after a user row",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": \"other\", \"continuedInSessionId\": \"child\"}\n",
   "want": "ordinary"
  },
  {
   "name": "a marker without a sessionId",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"continuedInSessionId\": \"child\"}\n",
   "want": "unknown"
  },
  {
   "name": "a marker with an empty sessionId",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": \"\", \"continuedInSessionId\": \"child\"}\n",
   "want": "unknown"
  },
  {
   "name": "a marker with a null sessionId",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": null, \"continuedInSessionId\": \"child\"}\n",
   "want": "unknown"
  },
  {
   "name": "a marker naming a path",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": \"s1\", \"continuedInSessionId\": \"../bad\"}\n",
   "want": "unknown"
  },
  {
   "name": "a marker naming its own session",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": \"s1\", \"continuedInSessionId\": \"s1\"}\n",
   "want": "unknown"
  },
  {
   "name": "a marker naming no successor",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": \"s1\", \"continuedInSessionId\": null}\n",
   "want": "unknown"
  },
  {
   "name": "a marker with an empty successor",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": \"s1\", \"continuedInSessionId\": \"\"}\n",
   "want": "unknown"
  },
  {
   "name": "a marker without a successor",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": \"s1\"}\n",
   "want": "unknown"
  },
  {
   "name": "metadata only",
   "text": "{\"type\": \"custom-title\", \"sessionId\": \"s1\", \"customTitle\": \"name\"}\n",
   "want": "unknown"
  },
  {
   "name": "nothing",
   "text": "",
   "want": "unknown"
  },
  {
   "name": "a torn last line after a user row",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\":\"user\"\n",
   "want": "ordinary"
  },
  {
   "name": "a marker naming a number as successor",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": \"s1\", \"continuedInSessionId\": 42}\n",
   "want": "unknown"
  },
  {
   "name": "a marker naming true as successor",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": \"s1\", \"continuedInSessionId\": true}\n",
   "want": "unknown"
  },
  {
   "name": "a marker naming an array as successor",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": \"s1\", \"continuedInSessionId\": []}\n",
   "want": "unknown"
  },
  {
   "name": "a marker naming an object as successor",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": \"s1\", \"continuedInSessionId\": {}}\n",
   "want": "unknown"
  },
  {
   "name": "a marker with a number sessionId after a user row",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": 42, \"continuedInSessionId\": \"child\"}\n",
   "want": "ordinary"
  },
  {
   "name": "a marker with a zero sessionId after a user row",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": 0, \"continuedInSessionId\": \"child\"}\n",
   "want": "unknown"
  },
  {
   "name": "a marker with a false sessionId after a user row",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": false, \"continuedInSessionId\": \"child\"}\n",
   "want": "unknown"
  },
  {
   "name": "a marker with an array sessionId after a user row",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": [], \"continuedInSessionId\": \"child\"}\n",
   "want": "ordinary"
  },
  {
   "name": "a user row with a number type after a user row",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": 7, \"sessionId\": \"s1\"}\n",
   "want": "ordinary"
  },
  {
   "name": "a JSON value that is not an object after a marker",
   "text": "{\"type\": \"user\", \"sessionId\": \"s1\", \"message\": {\"content\": \"work\"}}\n{\"type\": \"continued-in\", \"sessionId\": \"s1\", \"continuedInSessionId\": \"child\"}\n42\n",
   "want": "continued",
   "next": "child"
  }
 ]
}
