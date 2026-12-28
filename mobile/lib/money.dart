/// Money is whole kobo (int), never floating point (AGENTS.md §2.9).
String formatNaira(int kobo) {
  final neg = kobo < 0;
  final abs = kobo.abs();
  final naira = (abs ~/ 100).toString();
  final k = (abs % 100).toString().padLeft(2, '0');
  final grouped = StringBuffer();
  for (var i = 0; i < naira.length; i++) {
    if (i > 0 && (naira.length - i) % 3 == 0) grouped.write(',');
    grouped.write(naira[i]);
  }
  return '${neg ? '-' : ''}₦$grouped.$k';
}

/// Parses "1,500" or "1500.50" into kobo, or returns null when the text is not
/// a positive amount with at most two decimals.
int? parseNairaToKobo(String text) {
  final s = text.replaceAll(',', '').replaceAll('₦', '').trim();
  final m = RegExp(r'^(\d{1,12})(?:\.(\d{1,2}))?$').firstMatch(s);
  if (m == null) return null;
  final kobo = int.parse(m.group(1)!) * 100 + int.parse((m.group(2) ?? '0').padRight(2, '0'));
  return kobo > 0 ? kobo : null;
}

/// Formats an RFC 3339 UTC timestamp in West Africa Time (UTC+1, no DST).
String formatWat(String rfc3339) {
  final t = DateTime.tryParse(rfc3339);
  if (t == null) return '';
  final w = t.toUtc().add(const Duration(hours: 1));
  const months = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
  String two(int n) => n.toString().padLeft(2, '0');
  return '${w.day} ${months[w.month - 1]}, ${two(w.hour)}:${two(w.minute)}';
}
