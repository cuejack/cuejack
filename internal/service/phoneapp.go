package service

// PhoneApp says that this source tree has the phone app. The public tree
// leaves out the marked line, so its build offers no phone. Only offers ask
// this: what the daemon serves is the same in both.
const PhoneApp = len(""+
	"") > 0
