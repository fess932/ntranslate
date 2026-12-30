# Made by ntranslate: shows a Godot game in Russian. To undo, delete the file
# override.cfg next to the game, or its lines about ntranslate.
extends Node

const LETTERS := "[A-Za-z]{2}"


class Russian extends Translation:
	var exact := {}
	var patterns := []
	var fragments := []
	var known := {}
	var unseen := {}
	var letters := RegEx.create_from_string(LETTERS)

	func load_texts(texts: Dictionary) -> void:
		var escape := RegEx.create_from_string("([\\\\^$.|?*+()\\[\\]{}])")
		var slot := RegEx.create_from_string("%[.\\d]*[sdf]")
		for en in texts:
			exact[en] = texts[en]
			if slot.search(en):
				var parts := slot.sub(en, "\u0001", true).split("\u0001")
				var solid := 0
				for i in parts.size():
					solid += parts[i].strip_edges().length()
					parts[i] = escape.sub(parts[i], "\\$1", true)
				if solid >= 3:
					patterns.append([RegEx.create_from_string("(?s)^" + "(.*?)".join(parts) + "$"), slot.sub(texts[en], "\u0001", true)])
			elif en.length() > 2 and (en != en.strip_edges() or en.ends_with(":")):
				fragments.append(en)
		fragments.sort_custom(func(a, b): return a.length() > b.length())

	func _get_message(src: StringName, _context: StringName) -> StringName:
		var s := String(src)
		if known.has(s):
			return known[s]
		var ru := ""
		if letters.search(s):
			ru = find(s, 0)
			if ru == "" and s.length() < 600 and unseen.size() < 5000:
				unseen[s] = true
		if known.size() > 20000:
			known.clear()
		known[s] = StringName(ru)
		return known[s]

	func find(s: String, depth: int) -> String:
		if exact.has(s):
			return exact[s]
		var bare := s.strip_edges()
		if bare != s and exact.has(bare):
			return s.replace(bare, exact[bare])
		if depth > 3:
			return ""
		for p in patterns:
			var m: RegExMatch = p[0].search(s)
			if m:
				var out: String = p[1]
				for i in range(1, m.get_group_count() + 1):
					var at := out.find("\u0001")
					if at < 0:
						break
					out = out.substr(0, at) + rest(m.get_string(i), depth) + out.substr(at + 1)
				return out
		for f in fragments:
			if s.begins_with(f):
				return exact[f] + rest(s.substr(f.length()), depth)
			if s.ends_with(f):
				return rest(s.substr(0, s.length() - f.length()), depth) + exact[f]
		return ""

	func rest(s: String, depth: int) -> String:
		var ru := find(s, depth + 1) if letters.search(s) else ""
		return ru if ru != "" else s


var russian: Russian
var folder := ""
var check := ""


func _init() -> void:
	var exe := OS.get_executable_path()
	folder = exe.get_base_dir().path_join("ntranslate").path_join(exe.get_file().get_basename())
	check = OS.get_environment("NTRANSLATE_CHECK")
	if not FileAccess.file_exists(folder.path_join("texts.json")):
		folder = ""
		return  # another game in the same folder
	var patched := true
	if FileAccess.file_exists(folder.path_join("patch.pck")):
		patched = ProjectSettings.load_resource_pack(folder.path_join("patch.pck"))
	var texts = JSON.parse_string(FileAccess.get_file_as_string(folder.path_join("texts.json")))
	if not texts is Dictionary:
		texts = {}
	russian = Russian.new()
	russian.locale = "ru"
	russian.load_texts(texts)
	TranslationServer.add_translation(russian)
	TranslationServer.set_locale("ru")
	if check != "":
		report(patched, texts)


func report(patched: bool, texts: Dictionary) -> void:
	var bad := []
	var files = JSON.parse_string(FileAccess.get_file_as_string(folder.path_join("patched.json")))
	for f in files:
		var json := JSON.new()
		var body := FileAccess.get_file_as_string("res://" + f)
		if json.parse(body) != OK:
			bad.append(f + ": " + json.get_error_message())
		elif body.md5_text() != files[f]:
			bad.append(f + ": the game still reads its own file")
	var shown := 0
	for en in texts:
		if TranslationServer.translate(en) == texts[en]:
			shown += 1
	var out := FileAccess.open(check, FileAccess.WRITE)
	out.store_string(JSON.stringify({"patched": patched, "files": files.size(), "bad": bad, "texts": texts.size(), "shown": shown}))
	out.close()
	OS.kill(OS.get_process_id())


func _notification(what: int) -> void:
	if (what == NOTIFICATION_WM_CLOSE_REQUEST or what == NOTIFICATION_EXIT_TREE) and russian and check == "":
		keep_unseen()


# Text met in the game and not translated is left for the next run of
# ntranslate: some games make it up as they go, or hide it from the outside.
func keep_unseen() -> void:
	if russian.unseen.is_empty():
		return
	var name := folder.path_join("unseen.json")
	var old = JSON.parse_string(FileAccess.get_file_as_string(name)) if FileAccess.file_exists(name) else []
	if old is Array:
		for s in old:
			russian.unseen[s] = true
	var out := FileAccess.open(name, FileAccess.WRITE)
	if out:
		out.store_string(JSON.stringify(russian.unseen.keys(), " "))
