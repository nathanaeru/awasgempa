const catalogue = db.getSiblingDB("earthquake_db").earthquakes;
const rows = [
  ["demo-before", "2025-12-31T16:59:59.999Z", 3.2, [106.82, -6.18]],
  ["demo-a", "2025-12-31T17:00:00.000Z", 4, [106.82, -6.18]],
  ["demo-b", "2025-12-31T17:00:00.000Z", 5, [106.85, -6.18]],
  ["demo-c", "2026-01-01T17:00:00.000Z", 6, [110, -7]],
  ["demo-d", "2026-01-03T00:00:00.000Z", 7, [106.82, -6.18]],
];
if (catalogue.countDocuments({event_id: {$nin: rows.map(row => row[0])}}, {limit: 1})) {
  throw new Error("QA seed refused: database contains non-fixture earthquake records");
}
for (const [event_id, time, magnitude, coordinates] of rows) {
  const doc = {event_id, datetime: new Date(time), magnitude, depth_km: 10,
    region: "Synthetic fixture", location: {type: "Point", coordinates}, created_at: new Date(time)};
  if (event_id !== "demo-a") doc.potential = "Synthetic fixture note";
  catalogue.updateOne({event_id}, {$setOnInsert: doc}, {upsert: true});
}
printjson({fixture_records: catalogue.countDocuments()});
