import json, sys
out_dir = sys.argv[1]
M = "__KEEP_CURRENT__"
prov = {"added": "2026-11-30", "by": "C-01", "source": "written"}

def doc(desc, op, vecs):
    return {"$schema": "meta/vector.schema.json", "area": "config", "desc": desc, "format": 1, "op": op, "vectors": vecs}

mask = [
    ("multiline", "a multi-line value is the mark; continuation lines never copied (KF-0005, REQ-RM-1124)",
     "[network]\nwifi_channel = 6\n  7\n# c\n\t8\n[telegram]\nbot_token = 1234:x\n  tail-text\n",
     "[network]\nwifi_channel = " + M + "\n[telegram]\nbot_token = " + M + "\n"),
    ("line-forms-masked", "colon, indent, upper case and spacing forms are masked by the reader's tokenizer (KF-0275)",
     "[network]\n   wifi_channel=6\nWIFI_PSK: x7x7x7x7x7x7\n",
     "[network]\nwifi_channel = 6\nwifi_psk = " + M + "\n"),
    ("unknown-key-masked", "unknown keys and sections count as secret; empty values stay empty (F-04a 3.7.3)",
     "[network]\nno_such_key = abc\nempty_unknown =\n[no_such_section]\nk = v\n",
     "[network]\nno_such_key = " + M + "\nempty_unknown = \n[no_such_section]\nk = " + M + "\n"),
    ("admin-password", "the legacy plain admin password and its hash never reach the copy (REQ-CL-0404)",
     "[web]\nadmin_password = Chosen-Pass-Example\nadmin_password_hash = $pbkdf2-sha256$i=600000$c2FsdA$a2V5\n",
     "[web]\nadmin_password = " + M + "\nadmin_password_hash = " + M + "\n"),
    ("comments-ignored-dropped", "comments, ignored lines and lines before a header are not copied",
     "x = before\n# comment\n[]\nignored = 1\n[web]\n; c\nport = 8080\n",
     "[web]\nport = 8080\n"),
]
vm = [{"desc": d, "expect": {"output": {"text": o}}, "id": "config.bootcopy." + i, "input": {"text": t}, "provenance": prov}
      for i, d, t, o in mask]
cur = "# comment\n[network]\nwifi_psk: x7x7x7x7x7x7\nwifi_channel = 6\n[pppoe]\nuser = someone@example.com\n"
py = "# comment\n[network]\nwifi_psk: x7x7x7x7x7x7\nwifi_channel = 6\n[pppoe]\nuser = " + M + "\n"
nat = "# header\n[network]\nwifi_psk = " + M + "\nwifi_channel = 6\n[pppoe]\nuser = " + M + "\n"
edited = [
    ("bridge-python-written", "a copy Python's mask_secrets wrote is not an edit (F-04b 3.15 point 9)", py, False),
    ("no-record-python-rule", "a copy the native rule wrote is not an edit (F-04a 3.8.2)", nat, False),
    ("unedited", "the same setting lines with other comments and trailing spaces are not an edit (REQ-CL-0323)",
     "# other\n[network]   \nwifi_psk = " + M + "\n\nwifi_channel = 6\n[pppoe]\nuser = " + M + "\n", False),
    ("edited-partial", "a person's change of one value is an edit", nat.replace("= 6", "= 11"), True),
]
ve = [{"desc": d, "expect": {"output": {"edited": e}}, "id": "config.bootcopy." + i,
       "input": {"current": cur, "text": t}, "provenance": prov} for i, d, t, e in edited]
for name, d in (("mask.json", doc("native masking of the boot copy (F-04a 3.7.3)", "mask", vm)),
                ("edited.json", doc("the edited test without a record (F-04a 3.8.2)", "edited", ve))):
    with open(out_dir + "/" + name, "w") as f:
        json.dump(d, f, indent=2)
        f.write("\n")
