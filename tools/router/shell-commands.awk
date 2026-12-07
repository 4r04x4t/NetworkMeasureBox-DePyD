# shell-commands.awk (package RTFIX1, used by shell-tools.sh): prints the words in command
# position of a shell file, one per line. A small lexer whose quotes span lines: single
# quotes are skipped, double quotes are skipped except for a "$(" inside them, "$(" and a
# backquote start a command, $(( )) is a value, ; & | ( ) { } and the end of a line end a
# command, keywords and assignments before a command are passed over, the patterns of a case
# (after "in" and after ";;", up to ")") are skipped, a here-document's lines are skipped, a
# "#" at the start of a word ends the line. Only plain lower-case names are printed; a quoted
# or escaped part makes a word upper-case marked, so "$PROG" is never printed.

# flush ends the word: printed when it is a command name; case, in and esac are followed.
function flush() {
	if (word != "") {
		if (start && word ~ /^[A-Za-z_][A-Za-z0-9_]*=/) {
			word = ""
			return
		}
		if (start && word ~ /^(if|then|else|elif|do|while|until|!)$/) {
			word = ""
			return
		}
		if (casing && word == "in") {
			casing = 0
			cases++
			patt = 1
		} else if (start && word == "case") {
			casing = 1
		} else if (start && word == "esac") {
			cases--
		}
		if (start && word ~ /^[a-z][a-z0-9_.-]*$/) print word
		start = 0
	}
	word = ""
}

# pattern C: one character of a case pattern (up to its ")", or the esac of an empty case).
function pattern(c) {
	if (c == ")") {
		patt = 0
		word = ""
		start = 1
	} else if (substr($0, i, 4) == "esac") {
		patt = 0
		word = "esac"
		i += 3
	} else if (c == "'") {
		mode[++depth] = "s"
	} else if (c == "\"") {
		mode[++depth] = "d"
	}
}

# heredoc_start: "<<" at i; the terminator's word is kept and the next lines skipped up to it.
function heredoc_start(rest) {
	flush()
	rest = substr($0, i + 2)
	sub(/^-/, "", rest)
	if (match(rest, /^[ \t]*['"]?[A-Za-z_]+/)) {
		heredoc = substr(rest, RSTART, RLENGTH)
		gsub(/[ \t'"]/, "", heredoc)
	}
	i++
}

# skip_value: ${...} or $((...)) at i, nested brackets counted, quotes inside it not followed
# (they belong to the expansion); i ends on its closing bracket (or the line's end).
function skip_value(opn, cls, level, k, ch) {
	opn = substr($0, i + 1, 1)
	cls = opn == "{" ? "}" : ")"
	level = 0
	for (k = i + 1; k <= n; k++) {
		ch = substr($0, k, 1)
		if (ch == opn) level++
		else if (ch == cls && --level == 0) break
	}
	i = k
}

# plain C: one character outside quotes.
function plain(c, j) {
	if (c == "\\") {
		i++
		word = word "X"
	} else if (c == "'") {
		mode[++depth] = "s"
		word = word "Q"
	} else if (c == "\"") {
		mode[++depth] = "d"
		word = word "Q"
	} else if (c == "#" && word == "") {
		i = n + 1
	} else if (c == "<" && substr($0, i + 1, 1) == "<") {
		heredoc_start()
	} else if (substr($0, i, 2) == "${" || substr($0, i, 3) == "$((") {
		skip_value()
		word = word "N"
	} else if (c == "$" && substr($0, i + 1, 1) == "(") {
		i++
		flush()
		mode[++depth] = "o"
		start = 1
	} else if (c == ")" && depth > 0) {
		flush()
		depth--
	} else if (c ~ /[;&|(){}`]/) {
		flush()
		start = 1
		if (c == ";" && substr($0, i + 1, 1) == ";" && cases > 0) {
			patt = 1
			i++
		}
	} else if (c ~ /[ \t]/) {
		flush()
	} else {
		word = word c
	}
}

BEGIN {
	depth = 0
	mode[0] = "o"
	heredoc = ""
	cases = 0
	casing = 0
	patt = 0
}

{
	if (heredoc != "") {
		if ($0 ~ ("^\t*" heredoc "$")) heredoc = ""
		next
	}
	if (mode[depth] == "o") {
		word = ""
		start = 1
	}
	n = length($0)
	for (i = 1; i <= n; i++) {
		c = substr($0, i, 1)
		if (mode[depth] == "s") {
			if (c == "'") depth--
		} else if (mode[depth] == "d") {
			if (c == "\\") {
				i++
			} else if (substr($0, i, 2) == "${" || substr($0, i, 3) == "$((") {
				skip_value()
			} else if (c == "\"") {
				depth--
			} else if (c == "$" && substr($0, i + 1, 1) == "(") {
				i++
				mode[++depth] = "o"
				word = ""
				start = 1
			}
		} else if (patt) {
			pattern(c)
		} else {
			plain(c)
		}
	}
	if (mode[depth] == "o") flush()
}
