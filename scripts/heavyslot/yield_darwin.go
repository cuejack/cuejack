package main

// yielding is the command prefix that makes a check yield to everything
// else on the machine; its children inherit it. macOS schedules by QoS:
// nice does not change a process's priority. utility is below the default;
// background was several times slower.
func yielding() []string { return []string{"/usr/sbin/taskpolicy", "-c", "utility"} }
