"""Generate spec/vectors/config/pymask/*.json from Python's mask_secrets (config.py lines 80-105)."""
import json, re, sys, types

py_root, out_path = sys.argv[1], sys.argv[2]
sys.path.insert(0, py_root)
import nmb.common.redact  # noqa: pure module
src = open(py_root + "/nmb/config.py", encoding="utf-8").read().splitlines()
assert src[86].startswith("def mask_secrets"), src[86]
mod = {"re": re}
exec("\n".join(src[79:105]), mod)
mask_secrets = mod["mask_secrets"]

cases = [
    ("secrets and personal keys", "[network]\nwifi_psk = x7x7x7x7x7x7\nwifi_ssid = NMB-Example\n[pppoe]\nuser = someone@example.com\npassword = p4ss-example\n"),
    ("blank secret value stays", "[network]\nwifi_psk =\nwifi_psk2 =   \n"),
    ("continuation lines of a masked value dropped", "[telegram]\nbot_token = 12345:example\n  more-token-text\n\tand-more\nnext_key = 1\n"),
    ("continuation of a plain value kept", "[x]\nplain = a\n  b\n"),
    ("colon delimiter not masked (Python fault kept)", "[network]\nwifi_psk: x7x7x7x7x7x7\n"),
    ("indented key and spaces around =", "[a]\n   api_key\t=\t  v4lue-example  \n"),
    ("crlf and lone cr", "[a]\r\ntoken = t0k-example\r\nx = 1\rsecret = s3c-example"),
    ("no final newline", "[a]\npassword = p-example"),
    ("empty text", ""),
    ("personal suffix forms", "[c]\ncase_id = 42\nlogin = someone\nnot_a_userx = 1\nhostname = host.example.org\n"),
    ("case insensitive matcher", "[c]\nWIFI_PSK = x7x7x7x7x7x7\nAPI-KEY = abc-example\n"),
    ("unicode spaces", "[c]\n token =　t-example\n   \n"),
    ("form feed and vertical tab split", "[c]\ntoken = a\x0cb\x0bpassword = q-example\n"),
    ("next-line splits", "[c]\ntoken = a\u0085password = q x = 1 y = 2\n"),
    ("blank line ends masking", "[c]\ntoken = a\n\n  indented = 1\n"),
    ("whitespace-only continuation kept", "[c]\ntoken = a\n   \nz = 1\n"),
    ("comments copied", "# a comment\n; other\n[c]\n# token = in comment\n"),
    ("value is the mark already", "[c]\ntoken = __KEEP_CURRENT__\n"),
    ("key with other characters", "[c]\ntoken! = x\ntok/en = y\n"),
]
vectors = []
for i, (desc, text) in enumerate(cases):
    vectors.append({
        "desc": desc,
        "expect": {"output": {"text": mask_secrets(text)}},
        "id": "config.pymask.%02d" % (i + 1),
        "input": {"text": text},
        "provenance": {"added": "2026-11-30", "by": "C-01", "source": "recorded", "python": "same", "python_ref": "ad3758c", "ref": "nmb/config.py:87-105 mask_secrets"},
    })
doc = {"$schema": "meta/vector.schema.json", "area": "config",
       "desc": "Python's mask_secrets, recorded from its own output (O-F04-171)",
       "format": 1, "op": "pymask", "vectors": vectors}
with open(out_path, "w", encoding="utf-8") as f:
    json.dump(doc, f, indent=2, ensure_ascii=True, sort_keys=False)
    f.write("\n")
