package lease

import "testing"

func TestTarNamesItsArchiveInAnOption(t *testing.T) {
	archive := []string{"/r/web/o.tar", "/r/src"}
	attached := []string{"/r/src", "/r/web/o.tar"}
	checkShellArguments(t, []shellArgumentsCase{
		{`tar -c --file=web/o.tar src`, attached},
		{`tar -cfweb/o.tar src`, attached},
		{`tar -czvfweb/o.tar src`, attached},
		{`tar -c -fweb/o.tar src`, attached},
		{`tar --create --file web/o.tar src`, archive},
		{`tar cf web/o.tar src`, []string{"/r/cf", "/r/web/o.tar", "/r/src"}},
		{`tar -c -gweb/snapshot -fo.tar src`, []string{"/r/src", "/r/web/snapshot", "/r/o.tar"}},
		{`tar -c --listed-incremental=web/snapshot -f o.tar src`, []string{"/r/o.tar", "/r/src", "/r/web/snapshot"}},
		{`tar -t --index-file=web/list -f o.tar`, []string{"/r/o.tar", "/r/web/list"}},
	})
}

func TestTarNamesItsDirectoryInAnOption(t *testing.T) {
	extracted := []string{"/r/a.tar", "/r/web", "/r"}
	checkShellArguments(t, []shellArgumentsCase{
		{`tar -xf a.tar --directory=web`, extracted},
		{`tar -xf a.tar --dir=web`, extracted},
		{`tar -xf a.tar --cd=web`, extracted},
		{`tar -xf a.tar --one-top-level=web`, extracted},
		{`tar -xf a.tar -Cweb`, extracted},
		{`tar --ext -f a.tar --cd web`, extracted},
		{`tar -xfC.tar`, []string{"/r/C.tar", "/r"}},
		{`tar xCf web a.tar`, []string{"/r/xCf", "/r/web", "/r/a.tar", "/r"}},
	})
}

func TestTarReadsAreNotAttachedWrites(t *testing.T) {
	checkShellArguments(t, []shellArgumentsCase{
		{`tar -tf o.tar -Tfiles`, []string{"/r/o.tar"}},
		{`tar -tf o.tar -XCf`, []string{"/r/o.tar"}},
		{`tar -tf o.tar --exclude=web`, []string{"/r/o.tar"}},
		{`tar -tf o.tar --files-from=web/list`, []string{"/r/o.tar"}},
	})
}

func TestChdirMovesLikeCd(t *testing.T) {
	checkShellArguments(t, []shellArgumentsCase{
		{`chdir web; rm x.ts`, []string{"/r/x.ts", "/r/web/x.ts"}},
		{`chdir -P web && rm x.ts`, []string{"/r/x.ts", "/r/web/x.ts"}},
		{`builtin chdir web && rm x.ts`, []string{"/r/x.ts", "/r/web/x.ts"}},
		{`dash -c 'chdir web; rm x.ts'`, []string{"/r/x.ts", "/r/web/x.ts"}},
		{`chdir -; rm x.ts`, []string{"/r/x.ts", "x.ts"}},
	})
}
