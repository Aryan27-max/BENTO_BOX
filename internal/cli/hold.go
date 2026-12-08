package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
)

// HoldWindow keeps a window that exists only for Bento on screen until the
// user presses Enter. Double-clicking bento.exe opens such a window, as does
// double-clicking bento in a Linux file manager (see OpenInTerminal), and it
// would close, report and all, the moment Bento exits. In a terminal the user
// opened, it does nothing.
func HoldWindow(stdin io.Reader, stdout io.Writer) {
	holdWindow((ownsConsole() || reopenedInTerminal) && IsTerminal(os.Stdin), stdin, stdout)
}

func holdWindow(hold bool, stdin io.Reader, stdout io.Writer) {
	if !hold {
		return
	}
	fmt.Fprint(stdout, "\nPress Enter to close this window.")
	_, _ = bufio.NewReader(stdin).ReadString('\n')
}
