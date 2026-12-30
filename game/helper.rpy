# Put here by ntranslate for the time of one run and removed afterwards.
init 1999 python hide:

    import io, json, os, re, ast as pyast

    # In a script "list" is Ren'Py's own class, and plain lists are not of it.
    try:
        import builtins
    except ImportError:
        import __builtin__ as builtins

    MARK = u"@@NT@@"
    LITERAL = r'''(?:"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')'''
    MARKED = re.compile(r'''(?<![\w.])(?:__?|renpy\.notify|Notify|renpy\.input|Confirm)\(\s*(''' + LITERAL + r''')''', re.S)

    ANY = re.compile(LITERAL, re.S)
    NOT_TEXT = re.compile(r"""^[\s\W\d_]*$|^#|[\\/]\w|\w\.\w|\w_\w|==|^\w+\(|^[a-z][\w-]*$|%[Y-Zdmb]""")

    FILE = re.compile(r"\.(?:png|jpe?g|webp|avif|gif|svg|webm|mp4|mkv|avi|ogv|ogg|opus|mp3|wav|flac|ttf|otf|rpyc?|json|txt)\W*$|^\w+/", re.I)

    def reads_as_text(s):
        # Whether a string kept in a variable is meant to be read: a phrase,
        # or a word with a capital letter. Asking for too much does no harm,
        # translations apply only to what is shown.
        bare = re.sub(r"\{[^{}]*\}|\[[^\[\]]*\]", " ", s).strip()
        ws = re.findall(r"[A-Za-z']{2,}", bare)
        if FILE.search(bare) or NOT_TEXT.search(bare) and (len(ws) < 5 or "==" in bare):
            return False
        if len(ws) > 1:
            return any(w[0].isupper() for w in ws) or bare[-1:] in u".!?:…" or len(ws) > 3
        return bool(re.match(r"^[A-Z][a-z]{2,}[.!?:…]*$", bare))

    def dump(name, data):
        with io.open(os.path.join(os.environ["NTRANSLATE_OUT"], name), "w", encoding="utf-8") as f:
            f.write(u"" + json.dumps(data))

    def literal(expr):
        try:
            v = pyast.literal_eval(expr.strip())
        except Exception:
            return None
        return v if isinstance(v, (type(u""), str)) else None

    def where(fn):
        fn = fn.replace("\\", "/")
        common = "renpy/common" in fn
        for cut in ("renpy/common/", "/game/"):
            if cut in fn:
                fn = fn.split(cut)[-1]
        if fn.startswith("game/"):
            fn = fn[5:]
        return fn, common

    def extract():
        script = renpy.game.script
        SLNode = renpy.sl2.slast.SLNode
        strings, seen = [], set()

        def add(kind, s, node):
            if not s or s in seen:
                return
            fn, common = where(node.filename)
            if fn.startswith("tl/") or (common and ("_developer" in fn or "_errorhandling" in fn or "00gltest" in fn or "00console" in fn
                    or "00touchkeyboard" in fn or "00performance" in fn or "00director" in fn)):
                return
            if kind == "ui" and len(re.findall(r"[^\W_]", re.sub(r"\{[^{}]*\}|\[[^\[\]]*\]", "", s))) < 2:
                return  # a key or a page mark, not a word
            seen.add(s)
            strings.append(dict(kind=kind, text=s, file=fn, line=node.linenumber, common=common))

        def marked(src, node):
            for m in MARKED.finditer(src):
                add("ui", literal(m.group(1)), node)
            if where(node.filename)[1]:
                return
            for m in ANY.finditer(re.sub(r"(?m)^\s*#.*$", "", src)):
                v = literal(m.group(0))
                if v and reads_as_text(v):
                    add("ui", v, node)

        def screen(o, node, done):
            if id(o) in done:
                return
            done.add(id(o))
            if isinstance(o, (type(u""), str)):
                marked(o, node)
            elif isinstance(o, (builtins.list, builtins.tuple)):
                for i in o:
                    screen(i, node, done)
            elif isinstance(o, SLNode):
                shown = getattr(o, "displayable", None)
                shows = getattr(o, "name", None) or getattr(shown, "__name__", None) or type(shown).__name__
                if str(shows).lower().strip("_") in ("text", "textbutton", "label"):
                    for p in (getattr(o, "positional", None) or [])[:1]:
                        add("ui", literal(p), node)
                for k, v in list(vars(o).items()):
                    if k in ("location", "displayable", "parent"):
                        continue
                    screen(v, node, done)
            elif hasattr(o, "source") and isinstance(o.source, (type(u""), str)):
                marked(o.source, node)
            elif hasattr(o, "arguments"):
                screen(o.arguments, node, done)

        russian = [i for i in script.translator.languages if i and i.lower() in ("ru", "rus", "russian")]

        def translated(t):
            for lang in russian:
                n = script.translator.language_translates.get((t.identifier, lang))
                if n is not None:
                    return [getattr(i, "what", None) for i in list(getattr(n, "block", None) or [n])]
            return None

        names = {}

        def speaker(who):
            if who in names:
                return names[who]
            try:
                c = renpy.python.py_eval(who)
                n = c if isinstance(c, (type(u""), str)) else getattr(c, "name", None)
            except Exception:
                n = None
            names[who] = n if isinstance(n, (type(u""), str)) else None
            return names[who]

        files, order = {}, []
        dialogue = {}
        for fn, l in script.translator.file_translates.items():
            for label, t in l:
                dialogue[id(t)] = t

        # Before the scripts, where the same names are plain strings.
        for k, v in list(renpy.store.__dict__.items()):
            if isinstance(v, renpy.character.ADVCharacter) and isinstance(v.name, (type(u""), str)):
                if v.name and v.name not in seen:
                    seen.add(v.name)
                    strings.append(dict(kind="name", text=v.name, var=k, file="", line=0, common=False))

        inside = set()
        stmts = script.all_stmts or []
        for n in stmts:
            fn, common = where(n.filename)
            if fn.startswith("tl/") or os.path.basename(fn).startswith("zz_ntranslate"):
                continue
            t = type(n).__name__
            if t == "Menu":
                for item in n.items:
                    add("choice", item[0], n)
            if isinstance(getattr(n, "code", None), renpy.ast.PyCode):
                marked(n.code.source, n)
            if t in ("Show", "Scene") and n.imspec and n.imspec[0] and n.imspec[0][0] == "text":
                add("ui", literal(" ".join(n.imspec[0][1:])), n)
            if t == "UserStatement" and re.match(r"(?:call|show) screen\b", getattr(n, "line", None) or ""):
                marked(n.line, n)
            if t == "Screen":
                screen(n.screen, n, set())
            if common:
                continue
            if fn not in files:
                files[fn] = []
                order.append(fn)
            out = files[fn]
            if id(n) in dialogue:
                nodes = list(getattr(n, "block", None) or [n])
                lines = []
                for i in nodes:
                    inside.add(id(i))
                    what = getattr(i, "what", None)
                    try:
                        code = i.get_code(lambda s: MARK) if what is not None else i.get_code()
                    except TypeError:
                        code = i.get_code()
                    who = getattr(i, "who", None)
                    lines.append(dict(code=code, what=what, who=who, name=speaker(who) if who else None))
                out.append(dict(id=n.identifier.replace(".", "_"), line=n.linenumber, lines=lines, russian=translated(n)))
            elif id(n) in inside:
                continue
            elif t == "Menu":
                out.append(dict(anchor="menu", line=n.linenumber, choices=[i[0] for i in n.items]))
            elif t in ("Label", "Show", "Scene", "Hide", "Jump", "Call", "If", "While", "UserStatement", "Python", "With"):
                a = getattr(n, "imspec", None)
                a = a[0] if a else (getattr(n, "name", "") if t == "Label" else getattr(n, "line", getattr(n, "target", getattr(n, "label", ""))))
                out.append(dict(anchor=u"%s %s" % (t, a if isinstance(a, (tuple, str, type(u""))) else ""), line=n.linenumber))

        # Text the game puts together as it starts, such as gui.about.
        for space, d in list(renpy.python.store_dicts.items()):
            if space.startswith("store._") or space == "store.build":
                continue
            for k, v in list(d.items()):
                if not k.startswith("_") and isinstance(v, (type(u""), str)) and v not in seen and reads_as_text(v):
                    seen.add(v)
                    strings.append(dict(kind="ui", text=v, file=space.replace("store.", "") + "." + k, line=0, common=False))

        for s in strings:
            for lang in russian:
                ru = script.translator.strings[lang].translations.get(s["text"])
                if ru:
                    s["russian"] = ru

        fonts = []
        for d, fn in renpy.loader.listdirfiles():
            low = fn.lower()
            if low.startswith("tl/") or not low.endswith((".ttf", ".otf", ".ttc")):
                continue
            try:
                data = renpy.loader.load(fn).read()
            except Exception:
                continue
            out = "font%d" % len(fonts)
            with io.open(os.path.join(os.environ["NTRANSLATE_OUT"], out), "wb") as f:
                f.write(data)
            fonts.append(dict(name=fn, copy=out))

        dump("game.json", dict(
            title=renpy.config.name, renpy=renpy.version(),
            files=[dict(name=i, items=files[i]) for i in order if files[i]],
            strings=strings, fonts=fonts,
            languages=sorted(i for i in script.translator.languages if i)))
        return False

    def verify():
        lang = os.environ["NTRANSLATE_LANG"]
        tr = renpy.game.script.translator
        bad, total, missing = [], 0, 0
        for fn, l in tr.file_translates.items():
            for label, t in l:
                total += 1
                n = tr.language_translates.get((t.identifier, lang))
                if n is None:
                    missing += 1
                    continue
                for i in list(getattr(n, "block", None) or [n]):
                    what = getattr(i, "what", None)
                    err = renpy.check_text_tags(what) if what else None
                    if err:
                        bad.append(dict(id=t.identifier, error=u"" + err))
        for old, new in tr.strings[lang].translations.items():
            err = renpy.check_text_tags(new) if new else None
            if err and not renpy.check_text_tags(old):
                bad.append(dict(id=old, error=u"" + err))
        dump("verify.json", dict(total=total, missing=missing, bad=bad, strings=len(tr.strings[lang].translations)))
        return False

    renpy.arguments.register_command("ntranslate_extract", extract)
    renpy.arguments.register_command("ntranslate_verify", verify)
