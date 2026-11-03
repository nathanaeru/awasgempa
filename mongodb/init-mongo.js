db = db.getSiblingDB('earthquake_db');

// Buat koleksi
db.createCollection('earthquakes');
db.createCollection('users');

// Primary key
db.earthquakes.createIndex(
  { "datetime": 1, "location.coordinates": 1 },
  { unique: true }
);

// Indeks Geospasial 2dsphere
db.earthquakes.createIndex({ "location": "2dsphere" });
db.users.createIndex({ "last_known_location": "2dsphere" });

// Compound Index untuk pengurutan dan filter historis
db.earthquakes.createIndex({ "datetime": 1, "magnitude": -1 });

// Unique Index untuk mencegah duplikasi data gempa
db.earthquakes.createIndex({ "event_id": 1 }, { unique: true });